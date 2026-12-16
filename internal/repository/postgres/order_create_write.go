package postgres

import (
	"context"
	"fmt"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/domain"
	mailinfra "Selecto-Ecommerce/internal/infrastructure/email"
	orderservice "Selecto-Ecommerce/internal/service/orders"
	"Selecto-Ecommerce/internal/shared/money"
	"Selecto-Ecommerce/internal/shared/utils"
	"Selecto-Ecommerce/internal/shared/validation"

	"github.com/jackc/pgx/v5"
)

// orderAmounts keeps the charged total split into products and shipping.
type orderAmounts struct {
	Subtotal    money.Cents
	ShippingFee money.Cents
	Total       money.Cents
}

func insertOrder(ctx context.Context, tx pgx.Tx, cfg *config.Config, userID int, command orderservice.CreateCommand, amounts orderAmounts) (int, error) {
	var orderID int
	err := tx.QueryRow(ctx, `INSERT INTO orders (user_id, status, total, shipping_fee, expires_at, idempotency_key, request_hash, terms_version, terms_accepted_at)
		VALUES ($1, $2, $3, $4, NOW() + make_interval(secs => $5), NULLIF($6, ''), NULLIF($7, ''), $8, NOW()) RETURNING id`,
		userID, domain.OrderStatusPending, amounts.Total.DecimalString(), amounts.ShippingFee.DecimalString(),
		int(cfg.OrderPendingTTL.Seconds()), command.IdempotencyKey, command.RequestHash, command.TermsVersion,
	).Scan(&orderID)
	return orderID, err
}

func insertAttribution(ctx context.Context, tx pgx.Tx, orderID int, a orderservice.Attribution) error {
	_, err := tx.Exec(ctx, `INSERT INTO order_attribution(order_id,utm_source,utm_medium,utm_campaign,utm_content,utm_term,utm_id,fbclid,fbc,fbp,landing_path,referrer_host,captured_at,client_ip,client_user_agent)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, orderID, a.UTMSource, a.UTMMedium, a.UTMCampaign, a.UTMContent, a.UTMTerm, a.UTMID,
		a.FBCLID, a.FBC, a.FBP, a.LandingPath, a.ReferrerHost, a.CapturedAt, a.ClientIP, a.ClientUserAgent)
	return err
}

func insertShippingAddress(ctx context.Context, tx pgx.Tx, orderID int, profile validation.CustomerProfile, command orderservice.CreateCommand) error {
	_, err := tx.Exec(ctx, `INSERT INTO order_shipping_addresses (
		order_id, recipient_first_name, recipient_last_name, dni, street_address, street_number,
		postal_code, province, locality, phone_number, requested_delivery_date
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		orderID, profile.FirstName, profile.LastName, profile.DNI, profile.StreetAddress, profile.StreetNumber,
		profile.PostalCode, profile.Province, profile.Locality, profile.PhoneNumber, command.RequestedDeliveryDate,
	)
	return err
}

func insertOrderItems(ctx context.Context, tx pgx.Tx, orderID int, items []reservedOrderItem) error {
	for _, item := range items {
		if _, err := tx.Exec(ctx, `INSERT INTO order_items (
			order_id, product_id, product_name_snapshot, sku_snapshot, quantity,
			price, original_unit_price, discount_percent, selected_options
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, orderID, item.productID, item.productName,
			item.sku, item.quantity, item.price.DecimalString(), item.originalPrice.DecimalString(),
			item.discountPercent, item.selectedOptions); err != nil {
			return err
		}
	}
	return nil
}

func insertOrderAuditAndEmail(ctx context.Context, tx pgx.Tx, cfg *config.Config, orderID int, email string, amounts orderAmounts) (int64, error) {
	metadata := fmt.Sprintf(`{"total_cents":%d}`, amounts.Total)
	if amounts.ShippingFee > 0 {
		metadata = fmt.Sprintf(`{"total_cents":%d,"shipping_fee_cents":%d}`, amounts.Total, amounts.ShippingFee)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_logs (actor_email, action, entity_type, entity_id, metadata)
		VALUES ($1, 'order_created', 'order', $2, $3)`, email, orderID, metadata); err != nil {
		return 0, err
	}
	publicID := utils.EncodeID(orderID)
	payload := map[string]any{
		"order_id": publicID,
		"total":    fmt.Sprintf("$ %.2f", amounts.Total.Float64()),
		"url":      cfg.StorefrontURL + "/cuenta/ordenes/" + publicID,
	}
	if amounts.ShippingFee > 0 {
		payload["subtotal"] = fmt.Sprintf("$ %.2f", amounts.Subtotal.Float64())
		payload["shipping_fee"] = fmt.Sprintf("$ %.2f", amounts.ShippingFee.Float64())
	}
	return mailinfra.EnqueueReturningID(ctx, tx, fmt.Sprintf("order-created:%d", orderID), email, "order_created", payload)
}

// enforcePendingOrderLimits stops one account from holding the catalogue with
// unpaid orders. The user row lock serializes concurrent creations of the same
// account, so the counts cannot be raced.
func enforcePendingOrderLimits(ctx context.Context, tx pgx.Tx, cfg *config.Config, userID int, items orderservice.PreparedItems) error {
	if _, err := tx.Exec(ctx, "SELECT 1 FROM users WHERE id=$1 FOR UPDATE", userID); err != nil {
		return err
	}
	const openOrders = `o.user_id=$1 AND o.status='pending' AND COALESCE(o.expires_at, o.created_at + make_interval(secs => $2)) > NOW()`
	ttl := int(cfg.OrderPendingTTL.Seconds())
	var pending int
	if err := tx.QueryRow(ctx, "SELECT COUNT(*) FROM orders o WHERE "+openOrders, userID, ttl).Scan(&pending); err != nil {
		return err
	}
	if pending >= orderservice.MaxPendingOrdersPerUser {
		return orderservice.ErrTooManyPendingOrders
	}
	rows, err := tx.Query(ctx, "SELECT oi.product_id, SUM(oi.quantity) FROM order_items oi JOIN orders o ON o.id=oi.order_id WHERE "+openOrders+" GROUP BY oi.product_id", userID, ttl)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var productID, reserved int
		if err := rows.Scan(&productID, &reserved); err != nil {
			return err
		}
		if reserved+items.QuantityByProduct[productID] > orderservice.MaxQuantityPerItem && items.QuantityByProduct[productID] > 0 {
			return orderservice.ErrPendingQuantityLimit
		}
	}
	return rows.Err()
}
