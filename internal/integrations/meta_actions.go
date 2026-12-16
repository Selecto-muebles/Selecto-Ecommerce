package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"Selecto-Ecommerce/internal/infrastructure/metaads"
)

var (
	ErrInvalidChange  = errors.New("invalid change")
	ErrBudgetLimit    = errors.New("the budget exceeds the limit set in the admin")
	ErrOtherAdAccount = errors.New("the campaign belongs to another ad account")
	graphID           = regexp.MustCompile(`^[0-9]{5,25}$`)
	accountID         = regexp.MustCompile(`^act_[0-9]{5,25}$`)
)

type MetaOptions struct {
	Accounts []metaads.Account `json:"accounts"`
	Pixels   []metaads.Named   `json:"pixels"`
	Pages    []metaads.Named   `json:"pages"`
}

// MetaOptions lists what the connected person can use, to choose from.
func (h *Hub) MetaOptions(ctx context.Context, account string) (MetaOptions, error) {
	out := MetaOptions{Accounts: []metaads.Account{}, Pixels: []metaads.Named{}, Pages: []metaads.Named{}}
	current, settings, err := h.metaSession(ctx)
	if err != nil {
		return out, err
	}
	if out.Accounts, err = h.meta.Accounts(ctx, current.Token); err != nil {
		return out, err
	}
	if account == "" {
		account = settings.AdAccountID
	}
	if account == "" {
		return out, nil
	}
	if !accountID.MatchString(account) {
		return out, ErrInvalidChange
	}
	if out.Pixels, err = h.meta.Pixels(ctx, current.Token, account); err != nil {
		return out, err
	}
	out.Pages, err = h.meta.Pages(ctx, current.Token, account)
	return out, err
}

func (h *Hub) SaveMetaSettings(ctx context.Context, next MetaSettings, actor string) (MetaSettings, error) {
	current, previous, err := h.metaSession(ctx)
	if err != nil {
		return next, err
	}
	if !accountID.MatchString(next.AdAccountID) || (next.PixelID != "" && !graphID.MatchString(next.PixelID)) || (next.PageID != "" && !graphID.MatchString(next.PageID)) ||
		next.MaxDailyBudgetCents < 0 || next.MaxDailyBudgetCents > 100_000_000_00 || (next.ServerEvents && next.PixelID == "") {
		return next, ErrInvalidChange
	}
	accounts, err := h.meta.Accounts(ctx, current.Token)
	if err != nil {
		return next, err
	}
	found := false
	for _, account := range accounts {
		if account.ID == next.AdAccountID {
			next.AdAccountName, next.Currency, next.TimeZone, found = account.Name, account.Currency, account.TimeZone, true
		}
	}
	if !found {
		return next, ErrOtherAdAccount
	}
	next.ServerEventsSince = nil
	if next.ServerEvents {
		next.ServerEventsSince = previous.ServerEventsSince
		if !previous.ServerEvents || previous.ServerEventsSince == nil {
			now := h.now().UTC()
			next.ServerEventsSince = &now
		}
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return next, err
	}
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return next, err
	}
	defer tx.Rollback(ctx)
	// With another ad account nothing is imported yet: the old date would make
	// the report show zeros as if they were real.
	if _, err := tx.Exec(ctx, `UPDATE integration_connections SET settings=$1,last_sync_at=CASE WHEN $2 THEN last_sync_at END,updated_at=NOW() WHERE provider='meta'`, encoded, previous.AdAccountID == next.AdAccountID); err != nil {
		return next, err
	}
	if err := audit(ctx, tx, actor, "meta_settings_updated", map[string]any{"before": previous, "after": next}); err != nil {
		return next, err
	}
	return next, tx.Commit(ctx)
}

type Campaigns struct {
	Campaigns []metaads.Entity `json:"campaigns"`
	AdSets    []metaads.Entity `json:"ad_sets"`
	Ads       []metaads.Entity `json:"ads"`
}

// LiveCampaigns reads the current status and budgets, not a stored copy: they
// are about to be changed.
func (h *Hub) LiveCampaigns(ctx context.Context) (Campaigns, error) {
	out := Campaigns{}
	current, settings, err := h.metaSession(ctx)
	if err != nil {
		return out, err
	}
	if settings.AdAccountID == "" {
		return out, ErrNotConnected
	}
	if out.Campaigns, err = h.meta.Campaigns(ctx, current.Token, settings.AdAccountID); err != nil {
		return out, err
	}
	if out.AdSets, err = h.meta.AdSets(ctx, current.Token, settings.AdAccountID); err != nil {
		return out, err
	}
	out.Ads, err = h.meta.Ads(ctx, current.Token, settings.AdAccountID)
	return out, err
}

type Change struct {
	Kind             string `json:"kind"`
	ID               string `json:"-"`
	Status           string `json:"status"`
	DailyBudgetCents *int64 `json:"daily_budget_cents"`
	// Expected is the budget the person saw; a different one means it changed
	// meanwhile in Ads Manager.
	ExpectedBudgetCents *int64 `json:"expected_budget_cents"`
	// IncludeChildren also turns on the paused ad sets and ads of a campaign,
	// as needed for the ones created from the admin.
	IncludeChildren bool `json:"include_children"`
}

// ChangeCampaign pauses, resumes or sets the daily budget of one entity. It
// spends real money, so every attempt is audited before it is sent.
func (h *Hub) ChangeCampaign(ctx context.Context, change Change, actor string) error {
	validStatus := change.Status == "" || change.Status == "ACTIVE" || change.Status == "PAUSED"
	if !graphID.MatchString(change.ID) || !validStatus || (change.Status == "") == (change.DailyBudgetCents == nil) ||
		(change.Kind != "campaign" && change.Kind != "adset" && change.Kind != "ad") || (change.Kind == "ad" && change.DailyBudgetCents != nil) {
		return ErrInvalidChange
	}
	current, settings, err := h.metaSession(ctx)
	if err != nil {
		return err
	}
	entity, err := h.meta.Entity(ctx, current.Token, change.ID, change.Kind)
	if err != nil {
		return err
	}
	if "act_"+strings.TrimPrefix(entity.AccountID, "act_") != settings.AdAccountID {
		return ErrOtherAdAccount
	}
	values := url.Values{}
	budget, _ := strconv.ParseInt(entity.DailyBudget, 10, 64)
	if change.DailyBudgetCents != nil {
		next := *change.DailyBudgetCents
		if budget <= 0 || next <= 0 || (change.ExpectedBudgetCents != nil && *change.ExpectedBudgetCents != budget) {
			return ErrInvalidChange
		}
		if next > budget && next > settings.MaxDailyBudgetCents {
			return ErrBudgetLimit
		}
		values.Set("daily_budget", strconv.FormatInt(next, 10))
	} else {
		if change.Status == "ACTIVE" && budget > 0 && budget > settings.MaxDailyBudgetCents {
			return ErrBudgetLimit
		}
		values.Set("status", change.Status)
	}
	children := []string{}
	if change.Status == "ACTIVE" && change.Kind == "campaign" {
		if children, err = h.campaignChildren(ctx, current.Token, settings, change, budget > 0); err != nil {
			return err
		}
	}
	record := map[string]any{"kind": change.Kind, "id": change.ID, "name": entity.Name, "before": map[string]any{"status": entity.Status, "daily_budget_cents": budget}, "change": change}
	if err := audit(ctx, h.Pool, actor, "meta_campaign_change_requested", record); err != nil {
		return err
	}
	// Children first: the campaign is the switch that starts spending.
	for _, child := range children {
		if err = h.meta.Update(ctx, current.Token, child, values); err != nil {
			break
		}
	}
	if err == nil {
		err = h.meta.Update(ctx, current.Token, change.ID, values)
	}
	if err != nil {
		_ = audit(context.WithoutCancel(ctx), h.Pool, actor, "meta_campaign_change_failed", map[string]any{"id": change.ID, "error": err.Error()})
		return err
	}
	return audit(context.WithoutCancel(ctx), h.Pool, actor, "meta_campaign_changed", record)
}

// campaignChildren returns what to turn on before the campaign and checks the
// budget that would start running when it lives in the ad sets.
func (h *Hub) campaignChildren(ctx context.Context, token string, settings MetaSettings, change Change, ownBudget bool) ([]string, error) {
	adSets, err := h.meta.AdSets(ctx, token, settings.AdAccountID)
	if err != nil {
		return nil, err
	}
	ids, total := []string{}, int64(0)
	for _, adSet := range adSets {
		if adSet.CampaignID != change.ID || (adSet.Status != "ACTIVE" && !(change.IncludeChildren && adSet.Status == "PAUSED")) {
			continue
		}
		budget, _ := strconv.ParseInt(adSet.DailyBudget, 10, 64)
		total += budget
		if adSet.Status == "PAUSED" {
			ids = append(ids, adSet.ID)
		}
	}
	if !ownBudget && total > settings.MaxDailyBudgetCents {
		return nil, ErrBudgetLimit
	}
	if !change.IncludeChildren {
		return ids, nil
	}
	ads, err := h.meta.Ads(ctx, token, settings.AdAccountID)
	if err != nil {
		return nil, err
	}
	for _, ad := range ads {
		if ad.CampaignID == change.ID && ad.Status == "PAUSED" {
			ids = append([]string{ad.ID}, ids...)
		}
	}
	return ids, nil
}
