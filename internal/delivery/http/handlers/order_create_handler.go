package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/delivery/http/middleware"
	"Selecto-Ecommerce/internal/infrastructure/database"
	mailinfra "Selecto-Ecommerce/internal/infrastructure/email"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	orderservice "Selecto-Ecommerce/internal/service/orders"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/collection"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
)

func CreateOrderHandler(db *database.DB, cfg *config.Config, logger *slog.Logger, notifiers ...mailinfra.DispatchNotifier) gin.HandlerFunc {
	creator := orderservice.NewCreator(postgresrepo.NewOrderRepository(db, cfg), logger)
	return func(c *gin.Context) {
		var input CreateOrderInput
		if err := c.ShouldBindJSON(&input); err != nil || strings.TrimSpace(input.TermsVersion) == "" {
			apperrors.BadRequest(c, "invalid input")
			return
		}
		attribution := orderAttribution(c, input.Attribution, time.Now())
		input.Attribution = nil
		rawRequest, err := json.Marshal(input)
		if err != nil {
			apperrors.BadRequest(c, "invalid input")
			return
		}
		result, err := creator.Create(c, orderservice.CreateInput{
			Email: fmt.Sprint(c.MustGet("email")), IdempotencyKey: c.GetHeader("Idempotency-Key"), RawRequest: rawRequest,
			TermsVersion: input.TermsVersion, Attribution: attribution,
			Items: collection.Map(input.Items, func(item OrderItemInput) orderservice.Item {
				return orderservice.Item{ProductID: item.ProductID.Int(), Quantity: item.Quantity, SelectedOptions: item.SelectedOptions}
			}),
			Shipping: serviceShippingInput(input.ShippingAddress),
			Now:      time.Now(),
		})
		if err != nil {
			handleCreateOrderError(c, err)
			return
		}
		mailinfra.NotifyAfterCommit(c.Request.Context(), result.EmailOutboxID, notifiers...)
		status := http.StatusCreated
		if result.Replayed {
			status = http.StatusOK
		}
		payload := gin.H{
			"order_id": utils.EncodeID(result.OrderID), "status": result.Status, "total": result.Total.Float64(),
			"subtotal": result.Subtotal.Float64(), "shipping_fee": result.ShippingFee.Float64(),
		}
		if result.Replayed {
			payload["replayed"] = true
		}
		c.JSON(status, payload)
	}
}

func serviceShippingInput(input *CreateOrderShippingInput) *orderservice.ShippingInput {
	if input == nil {
		return nil
	}
	return &orderservice.ShippingInput{Profile: input.normalizedProfile(), RequestedDeliveryDate: input.RequestedDeliveryDate}
}

func handleCreateOrderError(c *gin.Context, err error) {
	var invalidProduct orderservice.InvalidProductError
	var insufficient orderservice.InsufficientStockError
	var invalidOptions orderservice.ProductOptionsError
	var invalidShipping orderservice.InvalidShippingError
	switch {
	case errors.Is(err, orderservice.ErrInvalidIdempotencyKey):
		apperrors.BadRequest(c, err.Error())
	case errors.Is(err, orderservice.ErrEmptyOrder), errors.Is(err, orderservice.ErrTooManyItems), errors.Is(err, orderservice.ErrInvalidItem):
		apperrors.BadRequest(c, err.Error())
	case errors.Is(err, orderservice.ErrItemQuantityLimit):
		apperrors.JSON(c, http.StatusBadRequest, apperrors.CodeInvalidInput, err.Error(), gin.H{"max_quantity": orderservice.MaxQuantityPerItem})
	case errors.Is(err, orderservice.ErrOrderQuantityLimit):
		apperrors.JSON(c, http.StatusBadRequest, apperrors.CodeInvalidInput, err.Error(), gin.H{"max_total_quantity": orderservice.MaxTotalQuantityPerOrder})
	case errors.Is(err, orderservice.ErrUserNotFound):
		apperrors.JSON(c, http.StatusUnauthorized, apperrors.CodeUnauthorized, err.Error(), nil)
	case errors.Is(err, orderservice.ErrTooManyPendingOrders):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, err.Error(), gin.H{"max_pending_orders": orderservice.MaxPendingOrdersPerUser})
	case errors.Is(err, orderservice.ErrPendingQuantityLimit):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, err.Error(), gin.H{"max_quantity": orderservice.MaxQuantityPerItem})
	case errors.Is(err, orderservice.ErrIdempotencyConflict):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, err.Error(), nil)
	case errors.Is(err, orderservice.ErrInvalidTermsVersion):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, err.Error(), nil)
	case errors.As(err, &invalidProduct):
		apperrors.JSON(c, http.StatusBadRequest, apperrors.CodeInvalidInput, err.Error(), gin.H{"product_id": utils.EncodeID(invalidProduct.ProductID)})
	case errors.As(err, &insufficient):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeInsufficientStock, err.Error(), gin.H{"product_id": utils.EncodeID(insufficient.ProductID), "available": insufficient.Available})
	case errors.As(err, &invalidOptions):
		apperrors.JSON(c, http.StatusBadRequest, apperrors.CodeInvalidInput, err.Error(), gin.H{"product_id": utils.EncodeID(invalidOptions.ProductID)})
	case errors.As(err, &invalidShipping):
		apperrors.JSON(c, http.StatusBadRequest, apperrors.CodeInvalidInput, invalidShipping.PublicMessage, nil)
	default:
		apperrors.Internal(c)
	}
}

// orderAttribution keeps bounded text and drops anything malformed: a bad
// campaign link must never stop a purchase. Without consent nothing that
// identifies the visitor to Meta is stored, so the sale is never reported.
func orderAttribution(c *gin.Context, input *OrderAttributionInput, now time.Time) orderservice.Attribution {
	out := orderservice.Attribution{}
	if input == nil {
		return out
	}
	if input.AdsConsent {
		out.ClientIP, out.ClientUserAgent = middleware.ClientAddress(c), boundedText(c.Request.UserAgent(), 500)
		out.FBCLID, out.FBC, out.FBP = boundedText(input.FBCLID, 500), boundedText(input.FBC, 560), boundedText(input.FBP, 255)
	}
	out.UTMSource, out.UTMMedium, out.UTMCampaign = boundedText(input.UTMSource, 255), boundedText(input.UTMMedium, 255), boundedText(input.UTMCampaign, 255)
	out.UTMContent, out.UTMTerm, out.UTMID = boundedText(input.UTMContent, 255), boundedText(input.UTMTerm, 255), boundedText(input.UTMID, 255)
	out.LandingPath, out.ReferrerHost = boundedText(input.LandingPath, 255), boundedText(input.ReferrerHost, 255)
	if captured, err := time.Parse(time.RFC3339, input.CapturedAt); err == nil && captured.Before(now.Add(time.Hour)) && captured.After(now.AddDate(0, 0, -90)) {
		out.CapturedAt = &captured
	}
	return out
}

func boundedText(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == utf8.RuneError {
			return -1
		}
		return r
	}, strings.TrimSpace(value))
	if runes := []rune(value); len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}
