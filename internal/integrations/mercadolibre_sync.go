package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/mercadolibre"
)

const (
	mlHistory      = 365 * 24 * time.Hour // Mercado Libre returns up to 12 months
	mlWindow       = 7 * 24 * time.Hour
	mlOverlap      = time.Hour
	mlMaxOffset    = 1000
	mlRecheckBatch = 100
	mlCostBatch    = 150
)

// mlState is where the import stands. Backfill walks from a year ago to the
// moment of the connection; Updated is the last change already read.
type mlState struct {
	BackfillFrom *time.Time `json:"backfill_from,omitempty"`
	BackfillTo   *time.Time `json:"backfill_to,omitempty"`
	Updated      *time.Time `json:"updated,omitempty"`
}

// SyncMercadoLibre imports sales. It only reads: prices, stock and listings in
// Mercado Libre are never touched. A run cut by its deadline resumes where it
// was.
func (h *Hub) SyncMercadoLibre(ctx context.Context) error {
	return h.exclusive(ctx, MercadoLibre, func() error {
		current, err := h.open(ctx, MercadoLibre)
		if err != nil {
			return err
		}
		var state mlState
		if err := json.Unmarshal(current.State, &state); err != nil {
			return err
		}
		err = h.importMercadoLibre(ctx, current, &state)
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, mercadolibre.ErrThrottled) {
			h.Logger.Info("mercadolibre_sync_will_resume", "reason", err)
			err = nil
		}
		return h.finish(ctx, MercadoLibre, state, err)
	})
}

func (h *Hub) importMercadoLibre(ctx context.Context, current session, state *mlState) error {
	started := h.now().UTC()
	if state.Updated == nil {
		from := started.Add(-mlHistory)
		state.BackfillFrom, state.BackfillTo, state.Updated = &from, &started, &started
	}
	// Recent changes first: the reports matter more than old history.
	if err := h.importRange(ctx, current, "date_last_updated", state.Updated.Add(-mlOverlap), started); err != nil {
		return err
	}
	state.Updated = &started
	for state.BackfillFrom != nil {
		to := state.BackfillFrom.Add(mlWindow)
		if to.After(*state.BackfillTo) {
			to = *state.BackfillTo
		}
		if err := h.importRange(ctx, current, "date_created", *state.BackfillFrom, to); err != nil {
			return err
		}
		if !to.Before(*state.BackfillTo) {
			state.BackfillFrom, state.BackfillTo = nil, nil
			break
		}
		state.BackfillFrom = &to
	}
	if err := h.recheckOrders(ctx, current); err != nil {
		return err
	}
	return h.importShippingCosts(ctx, current)
}

// importRange splits a range with too many sales instead of paging deeper than
// Mercado Libre allows.
func (h *Hub) importRange(ctx context.Context, current session, field string, from, to time.Time) error {
	for offset := 0; ; offset += mercadolibre.PageSize {
		orders, total, err := h.ml.Orders(ctx, current.Token, current.AccountID, field, from, to, offset)
		if err != nil {
			return err
		}
		if offset == 0 && total > mlMaxOffset && to.Sub(from) > 2*time.Minute {
			middle := from.Add(to.Sub(from) / 2)
			if err := h.importRange(ctx, current, field, from, middle); err != nil {
				return err
			}
			return h.importRange(ctx, current, field, middle, to)
		}
		for _, order := range orders {
			if err := h.saveOrder(ctx, current.AccountID, order); err != nil {
				return err
			}
		}
		if len(orders) == 0 || offset+len(orders) >= total {
			return nil
		}
	}
}

// recheckOrders reads again the paid orders of the last 60 days, oldest check
// first: searches leave cancelled orders out, so a cancellation would otherwise
// keep counting as a sale.
func (h *Hub) recheckOrders(ctx context.Context, current session) error {
	rows, err := h.Pool.Query(ctx, `SELECT id FROM ml_orders WHERE seller_id=$1 AND status='paid' AND sold_at>NOW()-INTERVAL '60 days' AND checked_at<NOW()-INTERVAL '20 hours' ORDER BY checked_at LIMIT $2`, current.AccountID, mlRecheckBatch)
	if err != nil {
		return err
	}
	ids, err := collectIDs(rows)
	if err != nil {
		return err
	}
	for _, id := range ids {
		order, err := h.ml.Order(ctx, current.Token, id)
		if errors.Is(err, mercadolibre.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if err := h.saveOrder(ctx, current.AccountID, order); err != nil {
			return err
		}
	}
	return nil
}

func (h *Hub) importShippingCosts(ctx context.Context, current session) error {
	rows, err := h.Pool.Query(ctx, `SELECT DISTINCT o.shipping_id FROM ml_orders o LEFT JOIN ml_shipments s ON s.id=o.shipping_id
	 WHERE o.seller_id=$1 AND o.status='paid' AND o.shipping_id IS NOT NULL AND (s.id IS NULL OR (s.seller_cost_cents IS NULL AND s.attempts<6 AND s.updated_at<NOW()-INTERVAL '6 hours')) LIMIT $2`, current.AccountID, mlCostBatch)
	if err != nil {
		return err
	}
	ids, err := collectIDs(rows)
	if err != nil {
		return err
	}
	for _, id := range ids {
		var cents *int64
		cost, err := h.ml.ShippingCost(ctx, current.Token, id)
		switch {
		case err == nil:
			value := toCents(cost)
			cents = &value
		case errors.Is(err, mercadolibre.ErrGrantLost), errors.Is(err, mercadolibre.ErrThrottled), ctx.Err() != nil:
			return err
		default:
			// Some shipments have no cost to report: they stay as "no data".
			h.Logger.Info("mercadolibre_shipping_cost_unavailable", "shipment_id", id, "error", err)
		}
		if _, err := h.Pool.Exec(ctx, `INSERT INTO ml_shipments(id,seller_cost_cents,attempts) VALUES($1,$2,1)
		 ON CONFLICT(id) DO UPDATE SET seller_cost_cents=COALESCE(EXCLUDED.seller_cost_cents,ml_shipments.seller_cost_cents),attempts=ml_shipments.attempts+1,updated_at=NOW()`, id, cents); err != nil {
			return err
		}
	}
	return nil
}

func (h *Hub) saveOrder(ctx context.Context, sellerID string, order mercadolibre.Order) error {
	if order.ID <= 0 || order.Status == "" {
		return nil
	}
	sold := order.DateClosed
	if sold.IsZero() {
		sold = order.DateCreated
	}
	refunded := 0.0
	for _, payment := range order.Payments {
		refunded += payment.Refunded
	}
	var shipping *int64
	if order.Shipping.ID > 0 {
		shipping = &order.Shipping.ID
	}
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO ml_orders(id,seller_id,status,sold_at,total_cents,refunded_cents,currency,shipping_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8)
	 ON CONFLICT(id) DO UPDATE SET status=EXCLUDED.status,sold_at=EXCLUDED.sold_at,total_cents=EXCLUDED.total_cents,refunded_cents=EXCLUDED.refunded_cents,
	 currency=EXCLUDED.currency,shipping_id=COALESCE(EXCLUDED.shipping_id,ml_orders.shipping_id),checked_at=NOW()`,
		order.ID, sellerID, order.Status, sold, toCents(order.TotalAmount), toCents(refunded), order.CurrencyID, shipping); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ml_order_items WHERE order_id=$1`, order.ID); err != nil {
		return err
	}
	for index, line := range order.Items {
		if line.Quantity <= 0 {
			continue
		}
		sku, variation := line.Item.SellerSKU, ""
		if sku == "" {
			sku = line.Item.CustomField
		}
		if line.Item.VariationID > 0 {
			variation = strconv.FormatInt(line.Item.VariationID, 10)
		}
		var fee *int64
		if line.SaleFee != nil {
			// sale_fee is the commission of one unit.
			value := toCents(*line.SaleFee) * int64(line.Quantity)
			fee = &value
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ml_order_items(order_id,line,item_id,variation_id,title,sku,quantity,unit_price_cents,fee_cents) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			order.ID, index, line.Item.ID, variation, line.Item.Title, sku, line.Quantity, toCents(line.UnitPrice), fee); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func toCents(value float64) int64 { return int64(math.Round(value * 100)) }
