package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/metaads"
	"Selecto-Ecommerce/internal/shared/utils"
)

const (
	purchaseBatch    = 50
	purchaseAttempts = 8
)

type paidOrder struct {
	id                                      int
	total                                   float64
	paidAt                                  time.Time
	fbc, fbp, ip, agent                     string
	email, phone, first, last, postal, city string
}

// ReportPurchases tells Meta about paid orders that the browser may have missed.
// The event ID is the same one the pixel sends, so Meta counts each sale once.
func (h *Hub) ReportPurchases(ctx context.Context) error {
	current, settings, err := h.metaSession(ctx)
	if err != nil {
		return err
	}
	if !settings.ServerEvents || settings.PixelID == "" || settings.ServerEventsSince == nil {
		return nil
	}
	orders, err := h.unreportedOrders(ctx, *settings.ServerEventsSince)
	if err != nil {
		return err
	}
	var failures error
	for _, order := range orders {
		if order.agent == "" || (order.fbc == "" && order.fbp == "" && order.ip == "" && !settings.ShareCustomerData) {
			// Meta rejects web events without these; there is nothing to send.
			if err := h.markPurchase(ctx, order.id, "skipped", ""); err != nil {
				return err
			}
			continue
		}
		event, err := h.purchaseEvent(ctx, order, settings)
		if err == nil {
			err = h.meta.SendEvents(ctx, current.Token, settings.PixelID, []map[string]any{event})
		}
		if errors.Is(err, metaads.ErrGrantLost) {
			return err
		}
		status, detail := "sent", ""
		if err != nil {
			status, detail = "pending", err.Error()
			failures = errors.Join(failures, err)
			h.Logger.Warn("meta_purchase_not_reported", "order_id", order.id, "error", err)
		}
		if err := h.markPurchase(ctx, order.id, status, detail); err != nil {
			return err
		}
	}
	return failures
}

// ForgetVisitors clears the address and browser of each sale: they are only
// needed to report it, and Meta does not accept it after a week.
func (h *Hub) ForgetVisitors(ctx context.Context) error {
	_, err := h.Pool.Exec(ctx, `UPDATE order_attribution a SET client_ip='',client_user_agent='' WHERE client_user_agent<>'' AND (created_at<NOW()-INTERVAL '8 days'
	 OR EXISTS(SELECT 1 FROM meta_purchase_events e WHERE e.order_id=a.order_id AND e.status='sent'))`)
	return err
}

func (h *Hub) unreportedOrders(ctx context.Context, since time.Time) ([]paidOrder, error) {
	// Meta rejects events older than seven days.
	rows, err := h.Pool.Query(ctx, `SELECT o.id,o.total::FLOAT8,o.paid_at,a.fbc,a.fbp,a.client_ip,a.client_user_agent,u.email,COALESCE(s.phone_number,''),COALESCE(s.recipient_first_name,''),
	 COALESCE(s.recipient_last_name,''),COALESCE(s.postal_code,''),COALESCE(s.locality,'') FROM orders o JOIN users u ON u.id=o.user_id JOIN order_attribution a ON a.order_id=o.id
	 LEFT JOIN order_shipping_addresses s ON s.order_id=o.id LEFT JOIN meta_purchase_events e ON e.order_id=o.id
	 WHERE o.status='paid' AND o.paid_at>=$1 AND o.paid_at>NOW()-INTERVAL '6 days 12 hours' AND (e.order_id IS NULL OR (e.status='pending' AND e.next_attempt_at<=NOW())) ORDER BY o.paid_at LIMIT $2`, since, purchaseBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	orders := []paidOrder{}
	for rows.Next() {
		var o paidOrder
		if err := rows.Scan(&o.id, &o.total, &o.paidAt, &o.fbc, &o.fbp, &o.ip, &o.agent, &o.email, &o.phone, &o.first, &o.last, &o.postal, &o.city); err != nil {
			return nil, err
		}
		orders = append(orders, o)
	}
	return orders, rows.Err()
}

func (h *Hub) purchaseEvent(ctx context.Context, order paidOrder, settings MetaSettings) (map[string]any, error) {
	rows, err := h.Pool.Query(ctx, `SELECT product_id,quantity,price::FLOAT8 FROM order_items WHERE order_id=$1 ORDER BY id`, order.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	contents, ids, units := []map[string]any{}, []string{}, 0
	for rows.Next() {
		var product, quantity int
		var price float64
		if err := rows.Scan(&product, &quantity, &price); err != nil {
			return nil, err
		}
		id := utils.EncodeID(product)
		contents, ids, units = append(contents, map[string]any{"id": id, "quantity": quantity, "item_price": price}), append(ids, id), units+quantity
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	public := utils.EncodeID(order.id)
	user := map[string]any{"client_user_agent": order.agent}
	for key, value := range map[string]string{"client_ip_address": order.ip, "fbc": order.fbc, "fbp": order.fbp} {
		if value != "" {
			user[key] = value
		}
	}
	if settings.ShareCustomerData {
		for key, value := range map[string]string{
			"em": strings.ToLower(strings.TrimSpace(order.email)), "ph": argentinePhone(order.phone), "fn": letters(order.first), "ln": letters(order.last),
			"zp": strings.ToLower(strings.ReplaceAll(order.postal, " ", "")), "ct": letters(order.city), "country": "ar",
		} {
			if value != "" {
				digest := sha256.Sum256([]byte(value))
				user[key] = []string{hex.EncodeToString(digest[:])}
			}
		}
	}
	return map[string]any{
		"event_name": "Purchase", "event_time": order.paidAt.Unix(), "event_id": "purchase-" + public, "action_source": "website",
		"event_source_url": h.StorefrontURL + "/", "user_data": user,
		"custom_data": map[string]any{"currency": "ARS", "value": order.total, "order_id": public, "content_type": "product", "content_ids": ids, "contents": contents, "num_items": units},
	}, nil
}

func (h *Hub) markPurchase(ctx context.Context, orderID int, status, detail string) error {
	_, err := h.Pool.Exec(ctx, `INSERT INTO meta_purchase_events(order_id,status,attempts,next_attempt_at,last_error,sent_at) VALUES($1,$2,1,NOW()+INTERVAL '10 minutes',LEFT($3,500),CASE WHEN $2='sent' THEN NOW() END)
	 ON CONFLICT(order_id) DO UPDATE SET attempts=meta_purchase_events.attempts+1,status=CASE WHEN $2='pending' AND meta_purchase_events.attempts+1>=$4 THEN 'failed' ELSE $2 END,
	 next_attempt_at=NOW()+make_interval(mins=>10*POWER(2,LEAST(meta_purchase_events.attempts,6))::INT),last_error=LEFT($3,500),sent_at=CASE WHEN $2='sent' THEN NOW() END`, orderID, status, detail, purchaseAttempts)
	return err
}

// letters applies Meta's rule for names and cities: lowercase, no spaces or
// punctuation. Accents are kept, as UTF-8.
func letters(value string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" .,'-\t", r) {
			return -1
		}
		return r
	}, strings.ToLower(value))
}

// argentinePhone returns digits with the country code, or nothing when the
// number is not clearly complete: a wrong hash is worse than no hash.
func argentinePhone(value string) string {
	digits := strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, value)
	digits = strings.TrimLeft(digits, "0")
	if strings.HasPrefix(digits, "54") && len(digits) >= 12 {
		return digits
	}
	if len(digits) == 10 {
		return "549" + digits
	}
	return ""
}
