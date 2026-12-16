package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/domain"
	"Selecto-Ecommerce/internal/infrastructure/database"
	orderservice "Selecto-Ecommerce/internal/service/orders"
	"Selecto-Ecommerce/internal/shared/money"
	"Selecto-Ecommerce/internal/shared/validation"

	"github.com/jackc/pgx/v5"
)

type OrderRepository struct {
	db  *database.DB
	cfg *config.Config
}

func NewOrderRepository(db *database.DB, cfg *config.Config) *OrderRepository {
	return &OrderRepository{db: db, cfg: cfg}
}

type reservedOrderItem struct {
	productID       int
	productName     string
	sku             string
	quantity        int
	price           money.Cents
	originalPrice   money.Cents
	discountPercent int
	selectedOptions map[string]string
}

func (repository *OrderRepository) Create(ctx context.Context, command orderservice.CreateCommand) (orderservice.CreateResult, error) {
	tx, err := repository.db.Pool.Begin(ctx)
	if err != nil {
		return orderservice.CreateResult{}, err
	}
	defer tx.Rollback(ctx)

	userID, accountProfile, err := loadCustomerForOrder(ctx, tx, command.Email)
	if err != nil {
		return orderservice.CreateResult{}, err
	}
	if command.IdempotencyKey != "" {
		replayed, found, err := findIdempotentOrder(ctx, tx, userID, command.IdempotencyKey, command.RequestHash)
		if err != nil {
			return orderservice.CreateResult{}, err
		}
		if found {
			if err := tx.Commit(ctx); err != nil {
				return orderservice.CreateResult{}, err
			}
			return replayed, nil
		}
	}

	if err := enforcePendingOrderLimits(ctx, tx, repository.cfg, userID, command.PreparedItems); err != nil {
		return orderservice.CreateResult{}, err
	}

	shippingProfile := command.ShippingProfile
	var legalDocumentID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM legal_documents WHERE slug='terms' AND version=$1 AND published`, command.TermsVersion).Scan(&legalDocumentID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return orderservice.CreateResult{}, orderservice.ErrInvalidTermsVersion
		}
		return orderservice.CreateResult{}, err
	}
	if !command.ShippingProvided {
		shippingProfile = validation.NormalizeCustomerProfile(accountProfile)
	}
	if err := shippingProfile.Validate(); err != nil {
		message := "shipping address must be valid"
		if errors.Is(err, domain.ErrPostalCodeProvinceMismatch) {
			message = domain.ErrPostalCodeProvinceMismatch.Error()
		}
		return orderservice.CreateResult{}, orderservice.InvalidShippingError{Err: err, PublicMessage: message, PostalCode: shippingProfile.PostalCode, Province: shippingProfile.Province}
	}
	shippingFee, err := orderShippingFee(ctx, tx, shippingProfile.PostalCode)
	if err != nil {
		return orderservice.CreateResult{}, err
	}

	itemsByProduct := make(map[int][]orderservice.GroupedItem, len(command.PreparedItems.ProductIDs))
	for _, item := range command.PreparedItems.Grouped {
		itemsByProduct[item.ProductID] = append(itemsByProduct[item.ProductID], item)
	}
	subtotal, reserved, reservations, err := reserveProducts(ctx, tx, command.PreparedItems, itemsByProduct)
	if err != nil {
		return orderservice.CreateResult{}, err
	}
	amounts := orderAmounts{Subtotal: subtotal, ShippingFee: shippingFee, Total: subtotal + shippingFee}
	orderID, err := insertOrder(ctx, tx, repository.cfg, userID, command, amounts)
	if err != nil {
		return orderservice.CreateResult{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO legal_acceptances(user_id,order_id,document_id,accepted_at,source) VALUES($1,$2,$3,NOW(),'checkout')`, userID, orderID, legalDocumentID); err != nil {
		return orderservice.CreateResult{}, err
	}
	if err := insertShippingAddress(ctx, tx, orderID, shippingProfile, command); err != nil {
		return orderservice.CreateResult{}, err
	}
	if err := insertOrderItems(ctx, tx, orderID, reserved); err != nil {
		return orderservice.CreateResult{}, err
	}
	if err := insertAttribution(ctx, tx, orderID, command.Attribution); err != nil {
		return orderservice.CreateResult{}, err
	}
	outboxID, err := insertOrderAuditAndEmail(ctx, tx, repository.cfg, orderID, command.Email, amounts)
	if err != nil {
		return orderservice.CreateResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return orderservice.CreateResult{}, err
	}
	return orderservice.CreateResult{
		OrderID: orderID, UserID: userID, EmailOutboxID: outboxID, Status: string(domain.OrderStatusPending),
		Total: amounts.Total, Subtotal: amounts.Subtotal, ShippingFee: amounts.ShippingFee, Reservations: reservations,
	}, nil
}

func loadCustomerForOrder(ctx context.Context, tx pgx.Tx, email string) (int, validation.CustomerProfile, error) {
	var userID int
	var profile validation.CustomerProfile
	err := tx.QueryRow(ctx, `SELECT id, COALESCE(first_name, ''), COALESCE(last_name, ''), COALESCE(dni, ''),
		COALESCE(street_address, ''), COALESCE(street_number, ''), COALESCE(postal_code, ''),
		COALESCE(province, ''), COALESCE(locality, ''), COALESCE(phone_number, '') FROM users WHERE email=$1`, email).Scan(
		&userID, &profile.FirstName, &profile.LastName, &profile.DNI, &profile.StreetAddress, &profile.StreetNumber,
		&profile.PostalCode, &profile.Province, &profile.Locality, &profile.PhoneNumber,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, profile, orderservice.ErrUserNotFound
	}
	return userID, profile, err
}

func findIdempotentOrder(ctx context.Context, tx pgx.Tx, userID int, key, requestHash string) (orderservice.CreateResult, bool, error) {
	lockKey := fmt.Sprintf("create-order:%d:%s", userID, key)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", lockKey); err != nil {
		return orderservice.CreateResult{}, false, err
	}
	var orderID int
	var emailOutboxID int64
	var status, existingHash, totalDecimal, shippingDecimal string
	err := tx.QueryRow(ctx, `SELECT o.id, o.status, o.total::TEXT, o.shipping_fee::TEXT, COALESCE(o.request_hash, ''), COALESCE(e.id, 0)
		FROM orders o
		LEFT JOIN email_outbox e ON e.event_key = 'order-created:' || o.id::TEXT
		WHERE o.user_id=$1 AND o.idempotency_key=$2`, userID, key).Scan(&orderID, &status, &totalDecimal, &shippingDecimal, &existingHash, &emailOutboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return orderservice.CreateResult{}, false, nil
	}
	if err != nil {
		return orderservice.CreateResult{}, false, err
	}
	if existingHash != requestHash {
		return orderservice.CreateResult{}, false, orderservice.ErrIdempotencyConflict
	}
	total, err := money.FromDecimalString(totalDecimal)
	if err != nil {
		return orderservice.CreateResult{}, false, err
	}
	shippingFee, err := money.FromDecimalString(shippingDecimal)
	return orderservice.CreateResult{
		OrderID: orderID, UserID: userID, EmailOutboxID: emailOutboxID, Status: status,
		Total: total, Subtotal: total - shippingFee, ShippingFee: shippingFee, Replayed: true,
	}, true, err
}

// orderShippingFee applies the store shipping rule to the destination postal
// code inside the order transaction.
func orderShippingFee(ctx context.Context, tx pgx.Tx, postalCode string) (money.Cents, error) {
	settings, err := LoadStoreSettings(ctx, tx)
	if err != nil {
		return 0, err
	}
	fee, err := settings.OrderShippingCents(postalCode)
	if err != nil {
		return 0, orderservice.InvalidShippingError{Err: err, PublicMessage: domain.ErrInvalidPostalCode.Error()}
	}
	return money.Cents(fee), nil
}

func reserveProducts(ctx context.Context, tx pgx.Tx, prepared orderservice.PreparedItems, grouped map[int][]orderservice.GroupedItem) (money.Cents, []reservedOrderItem, []orderservice.Reservation, error) {
	var total money.Cents
	items := make([]reservedOrderItem, 0, len(prepared.Grouped))
	reservations := make([]orderservice.Reservation, 0, len(prepared.ProductIDs))
	for _, productID := range prepared.ProductIDs {
		quantity := prepared.QuantityByProduct[productID]
		var priceCents int64
		var stock int
		var productName, sku string
		var variantRaw []byte
		err := tx.QueryRow(ctx, "SELECT ROUND(price * 100)::BIGINT, stock, name, COALESCE(sku, ''), variant_values FROM products WHERE id=$1 AND active=TRUE FOR UPDATE", productID).Scan(&priceCents, &stock, &productName, &sku, &variantRaw)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, nil, orderservice.InvalidProductError{ProductID: productID}
		}
		if err != nil {
			return 0, nil, nil, err
		}
		if priceCents <= 0 {
			// A product without a price can never be charged: Mercado Pago would
			// bill only the rest of the cart.
			return 0, nil, nil, orderservice.InvalidProductError{ProductID: productID}
		}
		if stock < quantity {
			return 0, nil, nil, orderservice.InsufficientStockError{ProductID: productID, Available: stock}
		}
		variantValues := map[string]string{}
		if err := json.Unmarshal(variantRaw, &variantValues); err != nil {
			return 0, nil, nil, err
		}
		if len(variantValues) > 0 {
			keys := make([]string, 0, len(variantValues))
			for key := range variantValues {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			labels := make([]string, 0, len(keys))
			for _, key := range keys {
				labels = append(labels, key+": "+variantValues[key])
			}
			productName += " · " + strings.Join(labels, " · ")
		}
		for _, item := range grouped[productID] {
			if err := ValidateSelectedOptions(ctx, tx, productID, item.SelectedOptions); err != nil {
				return 0, nil, nil, orderservice.ProductOptionsError{ProductID: productID, Err: err}
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE products SET stock=stock-$1 WHERE id=$2", quantity, productID); err != nil {
			return 0, nil, nil, err
		}
		pricing := domain.CalculateVolumePrice(priceCents, quantity)
		price := money.Cents(pricing.DiscountedUnitPrice)
		originalPrice := money.Cents(pricing.OriginalUnitPrice)
		total += money.Cents(pricing.Subtotal)
		reservations = append(reservations, orderservice.Reservation{ProductID: productID, Quantity: quantity, RemainingStock: stock - quantity})
		for _, item := range grouped[productID] {
			selectedOptions := make(map[string]string, len(item.SelectedOptions)+len(variantValues))
			for key, value := range item.SelectedOptions {
				selectedOptions[key] = value
			}
			for key, value := range variantValues {
				if _, exists := selectedOptions[key]; !exists {
					selectedOptions[key] = value
				}
			}
			items = append(items, reservedOrderItem{
				productID: productID, productName: productName, sku: sku,
				quantity: item.Quantity, price: price, originalPrice: originalPrice,
				discountPercent: pricing.DiscountPercent, selectedOptions: selectedOptions,
			})
		}
	}
	return total, items, reservations, nil
}
