package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// AdFigures puts what Meta reports next to what the store sold. They are never
// added: both can describe the same sale.
type AdFigures struct {
	Spend        float64  `json:"spend"`
	Impressions  *int64   `json:"impressions"`
	Clicks       *int64   `json:"clicks"`
	Visits       *int64   `json:"visits"`
	ProductViews *int64   `json:"product_views"`
	Carts        *int64   `json:"carts"`
	Checkouts    *int64   `json:"checkouts"`
	MetaOrders   *int64   `json:"meta_orders"`
	MetaSales    *float64 `json:"meta_sales"`
	StoreOrders  int      `json:"store_orders"`
	StoreSales   float64  `json:"store_sales"`
	NewCustomers int      `json:"new_customers"`
}

type CampaignRow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	AdFigures
}

type AdRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CampaignID string `json:"campaign_id"`
	AdFigures
}

type MarketingDay struct {
	Day        string   `json:"day"`
	Spend      float64  `json:"spend"`
	StoreSales float64  `json:"store_sales"`
	MetaSales  *float64 `json:"meta_sales"`
}

// SourceRow is every paid order of the store, grouped by where it came from.
type SourceRow struct {
	Source string  `json:"source"`
	Orders int     `json:"orders"`
	Sales  float64 `json:"sales"`
}

type MarketingReport struct {
	Currency  string         `json:"currency"`
	Summary   AdFigures      `json:"summary"`
	Previous  AdFigures      `json:"previous"`
	Daily     []MarketingDay `json:"daily"`
	Campaigns []CampaignRow  `json:"campaigns"`
	Ads       []AdRow        `json:"ads"`
	Sources   []SourceRow    `json:"sources"`
}

// metaSales are the paid orders whose last known origin was a Meta ad.
const metaSales = `SELECT o.id,o.total,COALESCE(o.paid_at,o.created_at) AS at,a.utm_campaign,a.utm_id,a.utm_content,
 NOT EXISTS(SELECT 1 FROM orders p WHERE p.user_id=o.user_id AND p.status='paid' AND p.id<o.id) AS first_order
 FROM orders o JOIN order_attribution a ON a.order_id=o.id WHERE o.status='paid' AND COALESCE(o.paid_at,o.created_at)>=$2 AND COALESCE(o.paid_at,o.created_at)<$3
 AND (a.fbclid<>'' OR LOWER(a.utm_source) IN ('facebook','fb','instagram','ig','meta','facebook_ads','meta_ads'))`

const insightSums = `(COALESCE(SUM(spend_cents),0)/100.0)::FLOAT8,SUM(impressions)::BIGINT,SUM(clicks)::BIGINT,SUM(landing_views)::BIGINT,SUM(product_views)::BIGINT,SUM(carts)::BIGINT,SUM(checkouts)::BIGINT,SUM(purchases)::BIGINT,(SUM(purchase_value_cents)/100.0)::FLOAT8`

const insightRange = ` FROM meta_insights_daily WHERE ad_account_id=$1 AND day>=($2::TIMESTAMPTZ AT TIME ZONE 'America/Argentina/Buenos_Aires')::DATE AND day<($3::TIMESTAMPTZ AT TIME ZONE 'America/Argentina/Buenos_Aires')::DATE`

func (f *AdFigures) targets() []any {
	return []any{&f.Spend, &f.Impressions, &f.Clicks, &f.Visits, &f.ProductViews, &f.Carts, &f.Checkouts, &f.MetaOrders, &f.MetaSales}
}

func (s ReportStore) Marketing(ctx context.Context, r Range, accountID string) (MarketingReport, error) {
	report := MarketingReport{}
	var err error
	if report.Summary, err = s.adSummary(ctx, r, accountID); err != nil {
		return report, err
	}
	if report.Previous, err = s.adSummary(ctx, r.Previous(), accountID); err != nil {
		return report, err
	}
	if err := s.Pool.QueryRow(ctx, `SELECT COALESCE(MAX(currency),'')`+insightRange, accountID, r.From, r.To).Scan(&report.Currency); err != nil {
		return report, err
	}
	if report.Daily, err = s.adDaily(ctx, r, accountID); err != nil {
		return report, err
	}
	rows, err := s.Pool.Query(ctx, `WITH sales AS (`+metaSales+`),ads AS (SELECT campaign_id,(ARRAY_AGG(campaign_name ORDER BY day DESC))[1] AS name,`+named()+insightRange+` GROUP BY campaign_id)
	 SELECT a.*,COUNT(s.id)::INT,COALESCE(SUM(s.total),0)::FLOAT8,COUNT(s.id) FILTER(WHERE s.first_order)::INT FROM ads a
	 LEFT JOIN sales s ON a.campaign_id IN (s.utm_campaign,s.utm_id) OR LOWER(a.name)=LOWER(s.utm_campaign) GROUP BY a.campaign_id,a.name,a.spend,a.c1,a.c2,a.c3,a.c4,a.c5,a.c6,a.c7,a.c8 ORDER BY a.spend DESC LIMIT 200`, accountID, r.From, r.To)
	if err != nil {
		return report, err
	}
	if report.Campaigns, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (CampaignRow, error) {
		var c CampaignRow
		err := row.Scan(append(append([]any{&c.ID, &c.Name}, c.targets()...), &c.StoreOrders, &c.StoreSales, &c.NewCustomers)...)
		return c, err
	}); err != nil {
		return report, err
	}
	rows, err = s.Pool.Query(ctx, `WITH sales AS (`+metaSales+`),ads AS (SELECT ad_id,(ARRAY_AGG(ad_name ORDER BY day DESC))[1] AS name,MAX(campaign_id) AS campaign_id,`+named()+insightRange+` GROUP BY ad_id)
	 SELECT a.*,COUNT(s.id)::INT,COALESCE(SUM(s.total),0)::FLOAT8,COUNT(s.id) FILTER(WHERE s.first_order)::INT FROM ads a
	 LEFT JOIN sales s ON a.ad_id=s.utm_content GROUP BY a.ad_id,a.name,a.campaign_id,a.spend,a.c1,a.c2,a.c3,a.c4,a.c5,a.c6,a.c7,a.c8 ORDER BY a.spend DESC LIMIT 200`, accountID, r.From, r.To)
	if err != nil {
		return report, err
	}
	if report.Ads, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AdRow, error) {
		var a AdRow
		err := row.Scan(append(append([]any{&a.ID, &a.Name, &a.CampaignID}, a.targets()...), &a.StoreOrders, &a.StoreSales, &a.NewCustomers)...)
		return a, err
	}); err != nil {
		return report, err
	}
	report.Sources, err = s.sources(ctx, r)
	return report, err
}

func named() string {
	return `(COALESCE(SUM(spend_cents),0)/100.0)::FLOAT8 AS spend,SUM(impressions)::BIGINT AS c1,SUM(clicks)::BIGINT AS c2,SUM(landing_views)::BIGINT AS c3,SUM(product_views)::BIGINT AS c4,SUM(carts)::BIGINT AS c5,SUM(checkouts)::BIGINT AS c6,SUM(purchases)::BIGINT AS c7,(SUM(purchase_value_cents)/100.0)::FLOAT8 AS c8`
}

func (s ReportStore) adSummary(ctx context.Context, r Range, accountID string) (AdFigures, error) {
	var out AdFigures
	err := s.Pool.QueryRow(ctx, `WITH sales AS (`+metaSales+`) SELECT `+insightSums+`,(SELECT COUNT(*) FROM sales)::INT,(SELECT COALESCE(SUM(total),0) FROM sales)::FLOAT8,(SELECT COUNT(*) FROM sales WHERE first_order)::INT`+insightRange,
		accountID, r.From, r.To).Scan(append(out.targets(), &out.StoreOrders, &out.StoreSales, &out.NewCustomers)...)
	return out, err
}

func (s ReportStore) adDaily(ctx context.Context, r Range, accountID string) ([]MarketingDay, error) {
	const zone = `'America/Argentina/Buenos_Aires'`
	rows, err := s.Pool.Query(ctx, `WITH sales AS (`+metaSales+`) SELECT TO_CHAR(d,'YYYY-MM-DD'),(SELECT COALESCE(SUM(spend_cents),0)/100.0 FROM meta_insights_daily WHERE ad_account_id=$1 AND day=d::DATE)::FLOAT8,
	 (SELECT COALESCE(SUM(total),0) FROM sales WHERE (at AT TIME ZONE `+zone+`)::DATE=d::DATE)::FLOAT8,(SELECT SUM(purchase_value_cents)/100.0 FROM meta_insights_daily WHERE ad_account_id=$1 AND day=d::DATE)::FLOAT8
	 FROM GENERATE_SERIES(($2::TIMESTAMPTZ AT TIME ZONE `+zone+`)::DATE,(($3::TIMESTAMPTZ-INTERVAL '1 second') AT TIME ZONE `+zone+`)::DATE,'1 day') d ORDER BY d`, accountID, r.From, r.To)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MarketingDay])
}

func (s ReportStore) sources(ctx context.Context, r Range) ([]SourceRow, error) {
	rows, err := s.Pool.Query(ctx, `SELECT CASE WHEN a.order_id IS NULL THEN 'unknown' WHEN a.fbclid<>'' OR LOWER(a.utm_source) IN ('facebook','fb','instagram','ig','meta','facebook_ads','meta_ads') THEN 'meta'
	 WHEN a.utm_source<>'' THEN LOWER(a.utm_source) WHEN a.referrer_host<>'' THEN a.referrer_host ELSE 'direct' END,COUNT(*)::INT,SUM(o.total)::FLOAT8
	 FROM orders o LEFT JOIN order_attribution a ON a.order_id=o.id WHERE o.status='paid' AND COALESCE(o.paid_at,o.created_at)>=$1 AND COALESCE(o.paid_at,o.created_at)<$2 GROUP BY 1 ORDER BY 3 DESC LIMIT 20`, r.From, r.To)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[SourceRow])
}
