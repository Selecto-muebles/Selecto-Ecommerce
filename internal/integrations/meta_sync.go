package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/metaads"

	"github.com/jackc/pgx/v5"
)

// MetaSettings are the choices made in the admin once the account is connected.
type MetaSettings struct {
	AdAccountID   string `json:"ad_account_id"`
	AdAccountName string `json:"ad_account_name"`
	Currency      string `json:"currency"`
	TimeZone      string `json:"time_zone"`
	PixelID       string `json:"pixel_id"`
	PageID        string `json:"page_id"`
	// ServerEvents reports paid orders to Meta from the server.
	ServerEvents bool `json:"server_events"`
	// ServerEventsSince avoids reporting sales made before it was turned on.
	ServerEventsSince *time.Time `json:"server_events_since,omitempty"`
	// ShareCustomerData adds the hashed email, phone and name.
	ShareCustomerData bool `json:"share_customer_data"`
	// MaxDailyBudgetCents is the limit for any budget set from the admin. Zero
	// blocks raising budgets and creating ads.
	MaxDailyBudgetCents int64 `json:"max_daily_budget_cents"`
}

type metaState struct {
	Account string `json:"account,omitempty"`
	// Since is the next day to import; empty means the history is pending.
	Since string `json:"since,omitempty"`
}

const (
	metaHistoryDays = 180
	metaSettleDays  = 28 // Meta keeps correcting the last 28 days
	metaChunkDays   = 14
)

func collectIDs(rows pgx.Rows) ([]int64, error) {
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (h *Hub) metaSession(ctx context.Context) (session, MetaSettings, error) {
	current, err := h.open(ctx, Meta)
	if err != nil {
		return session{}, MetaSettings{}, err
	}
	var settings MetaSettings
	err = json.Unmarshal(current.Settings, &settings)
	return current, settings, err
}

// SyncMeta imports the ad results day by day.
func (h *Hub) SyncMeta(ctx context.Context) error {
	return h.exclusive(ctx, Meta, func() error {
		current, settings, err := h.metaSession(ctx)
		if err != nil || settings.AdAccountID == "" {
			return err
		}
		var state metaState
		if err := json.Unmarshal(current.State, &state); err != nil {
			return err
		}
		if state.Account != settings.AdAccountID {
			state = metaState{Account: settings.AdAccountID}
		}
		err = h.importInsights(ctx, current, settings, &state)
		if errors.Is(err, context.DeadlineExceeded) {
			h.Logger.Info("meta_sync_will_resume")
			err = nil
		}
		return h.finish(ctx, Meta, state, err)
	})
}

func (h *Hub) importInsights(ctx context.Context, current session, settings MetaSettings, state *metaState) error {
	location, err := time.LoadLocation(settings.TimeZone)
	if err != nil {
		location = time.FixedZone("ART", -3*60*60)
	}
	today := h.now().In(location)
	from := today.AddDate(0, 0, -metaHistoryDays)
	if pending, err := time.ParseInLocation(time.DateOnly, state.Since, location); err == nil {
		if settled := today.AddDate(0, 0, -metaSettleDays); pending.After(settled) {
			pending = settled
		}
		from = pending
	}
	for day := from; !day.After(today); day = day.AddDate(0, 0, metaChunkDays) {
		until := day.AddDate(0, 0, metaChunkDays-1)
		if until.After(today) {
			until = today
		}
		since, last := day.Format(time.DateOnly), until.Format(time.DateOnly)
		rows, err := h.meta.Insights(ctx, current.Token, settings.AdAccountID, since, last)
		if err != nil {
			return err
		}
		if err := h.saveInsights(ctx, settings, since, last, rows); err != nil {
			return err
		}
		state.Since = until.AddDate(0, 0, 1).Format(time.DateOnly)
	}
	return nil
}

// saveInsights replaces whole days, so a figure Meta withdraws disappears too.
func (h *Hub) saveInsights(ctx context.Context, settings MetaSettings, since, until string, rows []metaads.Insight) error {
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM meta_insights_daily WHERE ad_account_id=$1 AND day BETWEEN $2::TEXT::DATE AND $3::TEXT::DATE`, settings.AdAccountID, since, until); err != nil {
		return err
	}
	for _, row := range rows {
		spend, err := strconv.ParseFloat(row.Spend, 64)
		if err != nil {
			spend = 0
		}
		currency := row.Currency
		if currency == "" {
			currency = settings.Currency
		}
		if _, err := tx.Exec(ctx, `INSERT INTO meta_insights_daily(ad_account_id,day,ad_id,ad_name,adset_id,campaign_id,campaign_name,currency,spend_cents,impressions,clicks,landing_views,product_views,carts,checkouts,purchases,purchase_value_cents)
		 VALUES($1,$2::TEXT::DATE,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`, settings.AdAccountID, row.Day, row.AdID, row.AdName, row.AdSetID, row.CampaignID, row.CampaignName, currency, toCents(spend),
			whole(row.Impressions), whole(row.Clicks), count(row.Actions, metaads.LandingViews), count(row.Actions, metaads.ProductViews), count(row.Actions, metaads.Carts),
			count(row.Actions, metaads.Checkouts), count(row.Actions, metaads.Purchases), money(row.ActionValues, metaads.Purchases)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func whole(raw string) *int64 {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil
	}
	return &value
}

func count(actions []metaads.Action, names []string) *int64 {
	value := metaads.FirstAction(actions, names)
	if value == nil {
		return nil
	}
	rounded := int64(*value + 0.5)
	return &rounded
}

func money(actions []metaads.Action, names []string) *int64 {
	value := metaads.FirstAction(actions, names)
	if value == nil {
		return nil
	}
	cents := toCents(*value)
	return &cents
}
