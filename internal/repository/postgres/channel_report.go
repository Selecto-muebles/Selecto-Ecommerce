package postgres

import (
	"context"
	"time"

	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Range is a set of whole days in Argentina: [From, To).
type Range struct{ From, To time.Time }

func (r Range) Previous() Range { return Range{r.From.Add(-r.To.Sub(r.From)), r.From} }

// ChannelTotals uses nil for what is not known, never zero: a missing cost must
// not look like a profit.
type ChannelTotals struct {
	Orders        int      `json:"orders"`
	Units         int      `json:"units"`
	Sales         float64  `json:"sales"`
	PreviousSales float64  `json:"previous_sales"`
	Average       *float64 `json:"average"`
	Refunds       *float64 `json:"refunds"`
	Fees          *float64 `json:"fees"`
	Shipping      *float64 `json:"shipping"`
	Cost          *float64 `json:"cost"`
	Net           *float64 `json:"net"`
	// Units sold without a loaded cost and shipments without a known cost.
	UnitsWithoutCost     int `json:"units_without_cost"`
	ShipmentsWithoutCost int `json:"shipments_without_cost"`
	ItemsWithoutFee      int `json:"items_without_fee"`
}

type ChannelDay struct {
	Day          string  `json:"day"`
	Web          float64 `json:"web"`
	MercadoLibre float64 `json:"mercadolibre"`
}

type ChannelProduct struct {
	ID                string   `json:"id,omitempty"`
	Name              string   `json:"name"`
	Cost              *float64 `json:"cost"`
	WebUnits          int      `json:"web_units"`
	WebSales          float64  `json:"web_sales"`
	MercadoLibreUnits int      `json:"mercadolibre_units"`
	MercadoLibreSales float64  `json:"mercadolibre_sales"`
}

type ChannelReport struct {
	Web          ChannelTotals    `json:"web"`
	MercadoLibre ChannelTotals    `json:"mercadolibre"`
	Daily        []ChannelDay     `json:"daily"`
	Products     []ChannelProduct `json:"products"`
}

type ReportStore struct{ Pool *pgxpool.Pool }

// mlLine joins each sold line with its Selecto product: the manual link wins
// over the SKU. Two products with the same SKU are ambiguous and not linked.
const mlLine = `SELECT o.id,o.sold_at,i.item_id,i.variation_id,i.title,i.quantity,i.unit_price_cents,i.fee_cents,COALESCE(l.product_id,k.product_id) AS product_id
 FROM ml_orders o JOIN ml_order_items i ON i.order_id=o.id LEFT JOIN ml_listing_links l ON l.item_id=i.item_id AND l.variation_id=i.variation_id
 LEFT JOIN LATERAL (SELECT MIN(p.id) AS product_id FROM products p WHERE i.sku<>'' AND LOWER(p.sku)=LOWER(i.sku) AND p.archived_at IS NULL HAVING COUNT(*)=1) k ON TRUE
 WHERE o.seller_id=$3 AND o.status='paid' AND o.currency='ARS'`

func (s ReportStore) Channels(ctx context.Context, r Range, sellerID string) (ChannelReport, error) {
	report := ChannelReport{}
	var err error
	if report.Web, err = s.web(ctx, r); err != nil {
		return report, err
	}
	if report.MercadoLibre, err = s.mercadoLibre(ctx, r, sellerID); err != nil {
		return report, err
	}
	if report.Daily, err = s.daily(ctx, r, sellerID); err != nil {
		return report, err
	}
	report.Products, err = s.products(ctx, r, sellerID)
	return report, err
}

func (s ReportStore) web(ctx context.Context, r Range) (ChannelTotals, error) {
	var out ChannelTotals
	err := s.Pool.QueryRow(ctx, `WITH paid AS (SELECT id,total,COALESCE(paid_at,created_at) AS at FROM orders WHERE status='paid'),
	 lines AS (SELECT i.quantity,c.cost_cents FROM paid p JOIN order_items i ON i.order_id=p.id LEFT JOIN product_costs c ON c.product_id=i.product_id WHERE p.at>=$1 AND p.at<$2)
	 SELECT (SELECT COUNT(*) FROM paid WHERE at>=$1 AND at<$2)::INT,(SELECT COALESCE(SUM(total),0) FROM paid WHERE at>=$1 AND at<$2)::FLOAT8,
	 (SELECT COALESCE(SUM(total),0) FROM paid WHERE at>=$3 AND at<$1)::FLOAT8,(SELECT COALESCE(SUM(quantity),0) FROM lines)::INT,
	 (SELECT COALESCE(SUM(quantity),0) FROM lines WHERE cost_cents IS NULL)::INT,(SELECT SUM(quantity*cost_cents)/100.0 FROM lines)::FLOAT8`,
		r.From, r.To, r.Previous().From).Scan(&out.Orders, &out.Sales, &out.PreviousSales, &out.Units, &out.UnitsWithoutCost, &out.Cost)
	out.close()
	// The Mercado Pago fee and the real shipping cost of web orders are not
	// recorded, so there is no net figure to show for this channel.
	out.Net = nil
	return out, err
}

func (s ReportStore) mercadoLibre(ctx context.Context, r Range, sellerID string) (ChannelTotals, error) {
	var out ChannelTotals
	err := s.Pool.QueryRow(ctx, `WITH paid AS (SELECT * FROM ml_orders WHERE seller_id=$3 AND status='paid' AND currency='ARS'),
	 current AS (SELECT * FROM paid WHERE sold_at>=$1 AND sold_at<$2), lines AS (SELECT x.*,c.cost_cents FROM (`+mlLine+` AND o.sold_at>=$1 AND o.sold_at<$2) x LEFT JOIN product_costs c ON c.product_id=x.product_id),
	 shipments AS (SELECT DISTINCT c.shipping_id,s.seller_cost_cents FROM current c LEFT JOIN ml_shipments s ON s.id=c.shipping_id WHERE c.shipping_id IS NOT NULL)
	 SELECT (SELECT COUNT(*) FROM current)::INT,(SELECT COALESCE(SUM(total_cents),0)/100.0 FROM current)::FLOAT8,(SELECT COALESCE(SUM(total_cents),0)/100.0 FROM paid WHERE sold_at>=$4 AND sold_at<$1)::FLOAT8,
	 (SELECT SUM(refunded_cents)/100.0 FROM current)::FLOAT8,(SELECT COALESCE(SUM(quantity),0) FROM lines)::INT,(SELECT COALESCE(SUM(quantity),0) FROM lines WHERE cost_cents IS NULL)::INT,
	 (SELECT SUM(quantity*cost_cents)/100.0 FROM lines)::FLOAT8,(SELECT SUM(fee_cents)/100.0 FROM lines)::FLOAT8,(SELECT COUNT(*) FROM lines WHERE fee_cents IS NULL)::INT,
	 (SELECT SUM(seller_cost_cents)/100.0 FROM shipments)::FLOAT8,(SELECT COUNT(*) FROM shipments WHERE seller_cost_cents IS NULL)::INT`,
		r.From, r.To, sellerID, r.Previous().From).Scan(&out.Orders, &out.Sales, &out.PreviousSales, &out.Refunds, &out.Units, &out.UnitsWithoutCost,
		&out.Cost, &out.Fees, &out.ItemsWithoutFee, &out.Shipping, &out.ShipmentsWithoutCost)
	out.close()
	return out, err
}

// close derives the figures that only make sense with sales. Net is what is
// left after the fees and shipping known so far; the admin shows what is missing.
func (t *ChannelTotals) close() {
	if t.Orders == 0 {
		return
	}
	average := t.Sales / float64(t.Orders)
	t.Average = &average
	net := t.Sales
	for _, part := range []*float64{t.Refunds, t.Fees, t.Shipping} {
		if part != nil {
			net -= *part
		}
	}
	t.Net = &net
}

func (s ReportStore) daily(ctx context.Context, r Range, sellerID string) ([]ChannelDay, error) {
	const zone = `'America/Argentina/Buenos_Aires'`
	rows, err := s.Pool.Query(ctx, `SELECT TO_CHAR(d,'YYYY-MM-DD'),
	 (SELECT COALESCE(SUM(total),0) FROM orders WHERE status='paid' AND COALESCE(paid_at,created_at)>=$1 AND COALESCE(paid_at,created_at)<$2 AND (COALESCE(paid_at,created_at) AT TIME ZONE `+zone+`)::DATE=d::DATE)::FLOAT8,
	 (SELECT COALESCE(SUM(total_cents),0)/100.0 FROM ml_orders WHERE seller_id=$3 AND status='paid' AND currency='ARS' AND sold_at>=$1 AND sold_at<$2 AND (sold_at AT TIME ZONE `+zone+`)::DATE=d::DATE)::FLOAT8
	 FROM GENERATE_SERIES(($1::TIMESTAMPTZ AT TIME ZONE `+zone+`)::DATE,(($2::TIMESTAMPTZ-INTERVAL '1 second') AT TIME ZONE `+zone+`)::DATE,'1 day') d ORDER BY d`, r.From, r.To, sellerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ChannelDay])
}

func (s ReportStore) products(ctx context.Context, r Range, sellerID string) ([]ChannelProduct, error) {
	rows, err := s.Pool.Query(ctx, `WITH sold AS (
	 SELECT i.product_id,NULL::TEXT AS title,i.quantity AS web_units,i.quantity*i.price AS web_sales,0 AS ml_units,0::NUMERIC AS ml_sales FROM orders o JOIN order_items i ON i.order_id=o.id
	 WHERE o.status='paid' AND COALESCE(o.paid_at,o.created_at)>=$1 AND COALESCE(o.paid_at,o.created_at)<$2
	 UNION ALL SELECT x.product_id,CASE WHEN x.product_id IS NULL THEN x.title END,0,0,x.quantity,x.quantity*x.unit_price_cents/100.0 FROM (`+mlLine+` AND o.sold_at>=$1 AND o.sold_at<$2) x)
	 SELECT COALESCE(s.product_id,0),COALESCE(p.name,s.title,''),(c.cost_cents/100.0)::FLOAT8,SUM(s.web_units)::INT,SUM(s.web_sales)::FLOAT8,SUM(s.ml_units)::INT,SUM(s.ml_sales)::FLOAT8
	 FROM sold s LEFT JOIN products p ON p.id=s.product_id LEFT JOIN product_costs c ON c.product_id=s.product_id
	 GROUP BY s.product_id,s.title,p.name,c.cost_cents ORDER BY SUM(s.web_sales)+SUM(s.ml_sales) DESC,2 LIMIT 50`, r.From, r.To, sellerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ChannelProduct, error) {
		var item ChannelProduct
		var id int
		err := row.Scan(&id, &item.Name, &item.Cost, &item.WebUnits, &item.WebSales, &item.MercadoLibreUnits, &item.MercadoLibreSales)
		if id > 0 {
			item.ID = utils.EncodeID(id)
		}
		return item, err
	})
}

// Listing is a Mercado Libre publication seen in the sales.
type Listing struct {
	ItemID      string `json:"item_id"`
	VariationID string `json:"variation_id"`
	Title       string `json:"title"`
	SKU         string `json:"sku"`
	Units       int    `json:"units"`
	ProductID   string `json:"product_id,omitempty"`
	ProductName string `json:"product_name,omitempty"`
	LinkedBy    string `json:"linked_by"`
}

func (s ReportStore) Listings(ctx context.Context, sellerID string) ([]Listing, error) {
	rows, err := s.Pool.Query(ctx, `SELECT x.item_id,x.variation_id,(ARRAY_AGG(x.title ORDER BY x.sold_at DESC))[1],COALESCE((SELECT i.sku FROM ml_order_items i WHERE i.item_id=x.item_id AND i.variation_id=x.variation_id AND i.sku<>'' LIMIT 1),''),
	 SUM(x.quantity)::INT,COALESCE(x.product_id,0),COALESCE(p.name,''),CASE WHEN l.product_id IS NOT NULL THEN 'manual' WHEN x.product_id IS NOT NULL THEN 'sku' ELSE '' END
	 FROM (`+mlLine+` AND ($1::TIMESTAMPTZ IS NULL OR $2::TIMESTAMPTZ IS NULL)) x LEFT JOIN products p ON p.id=x.product_id LEFT JOIN ml_listing_links l ON l.item_id=x.item_id AND l.variation_id=x.variation_id
	 GROUP BY x.item_id,x.variation_id,x.product_id,p.name,l.product_id ORDER BY x.product_id IS NOT NULL,SUM(x.quantity) DESC,x.item_id LIMIT 500`, nil, nil, sellerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Listing, error) {
		var item Listing
		var id int
		err := row.Scan(&item.ItemID, &item.VariationID, &item.Title, &item.SKU, &item.Units, &id, &item.ProductName, &item.LinkedBy)
		if id > 0 {
			item.ProductID = utils.EncodeID(id)
		}
		return item, err
	})
}

// LinkListing sets or, with productID 0, removes the manual link.
func (s ReportStore) LinkListing(ctx context.Context, itemID, variationID string, productID int, actor string) error {
	if productID == 0 {
		_, err := s.Pool.Exec(ctx, `DELETE FROM ml_listing_links WHERE item_id=$1 AND variation_id=$2`, itemID, variationID)
		return err
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO ml_listing_links(item_id,variation_id,product_id,linked_by) SELECT $1,$2,id,$4 FROM products WHERE id=$3
	 ON CONFLICT(item_id,variation_id) DO UPDATE SET product_id=EXCLUDED.product_id,linked_by=EXCLUDED.linked_by,updated_at=NOW()`, itemID, variationID, productID, actor)
	return err
}

// SetCost stores the unit cost; zero removes it.
func (s ReportStore) SetCost(ctx context.Context, productID int, cents int64, actor string) (bool, error) {
	if cents == 0 {
		_, err := s.Pool.Exec(ctx, `DELETE FROM product_costs WHERE product_id=$1`, productID)
		return true, err
	}
	tag, err := s.Pool.Exec(ctx, `INSERT INTO product_costs(product_id,cost_cents,updated_by) SELECT id,$2,$3 FROM products WHERE id=$1
	 ON CONFLICT(product_id) DO UPDATE SET cost_cents=EXCLUDED.cost_cents,updated_by=EXCLUDED.updated_by,updated_at=NOW()`, productID, cents, actor)
	return tag.RowsAffected() == 1, err
}
