package handlers

import (
	"errors"
	"log/slog"
	"math"
	"net/http"

	"Selecto-Ecommerce/internal/domain"
	"Selecto-Ecommerce/internal/infrastructure/database"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/money"

	"github.com/gin-gonic/gin"
)

// storeSettingsEntityID identifies the single settings row in audit_logs.
const storeSettingsEntityID = 1

// storeSettingsPayload is the JSON contract shared by the storefront and the
// admin. Money travels in pesos with 2 decimals, like the rest of the API.
type storeSettingsPayload struct {
	SupportEmail             string               `json:"support_email"`
	SupportWhatsApp          string               `json:"support_whatsapp"`
	SupportHours             string               `json:"support_hours"`
	DeliveryTiming           string               `json:"delivery_timing"`
	FreeShippingPostalRanges []domain.PostalRange `json:"free_shipping_postal_ranges"`
	OutOfZoneShippingFee     float64              `json:"out_of_zone_shipping_fee"`
}

func storeSettingsResponse(settings domain.StoreSettings) storeSettingsPayload {
	ranges := settings.FreeShippingPostalRanges
	if ranges == nil {
		ranges = []domain.PostalRange{}
	}
	return storeSettingsPayload{
		SupportEmail: settings.SupportEmail, SupportWhatsApp: settings.SupportWhatsApp,
		SupportHours: settings.SupportHours, DeliveryTiming: settings.DeliveryTiming,
		FreeShippingPostalRanges: ranges,
		OutOfZoneShippingFee:     money.Cents(settings.OutOfZoneShippingCents).Float64(),
	}
}

func (payload storeSettingsPayload) settings() (domain.StoreSettings, error) {
	fee := payload.OutOfZoneShippingFee
	cents := math.Round(fee * 100)
	if math.IsNaN(fee) || math.IsInf(fee, 0) || math.Abs(fee*100-cents) > 1e-6 {
		return domain.StoreSettings{}, errors.New("out_of_zone_shipping_fee must have at most 2 decimals")
	}
	settings := domain.StoreSettings{
		SupportEmail: payload.SupportEmail, SupportWhatsApp: payload.SupportWhatsApp,
		SupportHours: payload.SupportHours, DeliveryTiming: payload.DeliveryTiming,
		FreeShippingPostalRanges: payload.FreeShippingPostalRanges, OutOfZoneShippingCents: int64(cents),
	}.Normalize()
	return settings, settings.Validate()
}

// PublicStoreSettingsHandler serves the commercial data shown by the storefront.
// It holds no personal data and changes rarely, so shared caches may keep it 60 s.
func PublicStoreSettingsHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		settings, err := postgresrepo.LoadStoreSettings(c, db.Pool)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		c.Header("Cache-Control", "public, max-age=60")
		c.JSON(http.StatusOK, storeSettingsResponse(settings))
	}
}

// ShippingQuoteHandler answers with the same rule applied when the order is created.
func ShippingQuoteHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		settings, err := postgresrepo.LoadStoreSettings(c, db.Pool)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		quote, err := settings.QuoteShipping(c.Query("postal_code"))
		if err != nil {
			apperrors.BadRequest(c, err.Error())
			return
		}
		c.Header("Cache-Control", "public, max-age=60")
		c.JSON(http.StatusOK, gin.H{
			"postal_code": quote.PostalCode, "free": quote.Free,
			"fee": money.Cents(quote.FeeCents).Float64(), "currency": domain.ShippingCurrency,
		})
	}
}

func AdminGetStoreSettingsHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		settings, err := postgresrepo.LoadStoreSettings(c, db.Pool)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, storeSettingsResponse(settings))
	}
}

// AdminReplaceStoreSettingsHandler replaces the whole settings object; omitted
// fields return to their defaults. The change and the previous values are audited
// in the same transaction.
func AdminReplaceStoreSettingsHandler(db *database.DB, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var payload storeSettingsPayload
		if err := c.ShouldBindJSON(&payload); err != nil {
			apperrors.BadRequest(c, "invalid input")
			return
		}
		settings, err := payload.settings()
		if err != nil {
			apperrors.BadRequest(c, err.Error())
			return
		}
		tx, err := db.Pool.Begin(c)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		defer tx.Rollback(c)
		actor := adminActor(c)
		before, err := postgresrepo.ReplaceStoreSettings(c, tx, settings, actor)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		if err := writeAuditTx(c, tx, actor, "store_settings_updated", "store_settings", storeSettingsEntityID, gin.H{
			"before": storeSettingsResponse(before), "after": storeSettingsResponse(settings),
		}); err != nil {
			apperrors.Internal(c)
			return
		}
		if err := tx.Commit(c); err != nil {
			apperrors.Internal(c)
			return
		}
		logger.Info("store_settings_updated", "free_shipping_ranges", len(settings.FreeShippingPostalRanges), "out_of_zone_fee_cents", settings.OutOfZoneShippingCents)
		c.JSON(http.StatusOK, storeSettingsResponse(settings))
	}
}
