package integrations

import (
	"context"
	"strings"
	"unicode/utf8"

	"Selecto-Ecommerce/internal/service/media"
)

type NewAd struct {
	Name             string `json:"name"`
	DailyBudgetCents int64  `json:"daily_budget_cents"`
	Message          string `json:"message"`
	Headline         string `json:"headline"`
	// Path is a page of the store, such as /productos/ABC.
	Path  string      `json:"path"`
	Asset media.Asset `json:"-"`
}

// CreateAd builds a whole campaign from a library photo. Everything is created
// paused: nothing is spent until a person turns it on.
func (h *Hub) CreateAd(ctx context.Context, ad NewAd, actor string) (string, error) {
	ad.Name, ad.Message, ad.Headline = strings.TrimSpace(ad.Name), strings.TrimSpace(ad.Message), strings.TrimSpace(ad.Headline)
	if !within(ad.Name, 3, 120) || !within(ad.Message, 1, 1000) || !within(ad.Headline, 1, 80) || ad.DailyBudgetCents <= 0 ||
		ad.Asset.Kind != "image" || ad.Asset.Status != "ready" || !strings.HasPrefix(ad.Path, "/") || strings.HasPrefix(ad.Path, "//") || strings.ContainsAny(ad.Path, "?#\\ \n") {
		return "", ErrInvalidChange
	}
	current, settings, err := h.metaSession(ctx)
	if err != nil {
		return "", err
	}
	if settings.AdAccountID == "" || settings.PixelID == "" || settings.PageID == "" {
		return "", ErrNotConnected
	}
	if ad.DailyBudgetCents > settings.MaxDailyBudgetCents {
		return "", ErrBudgetLimit
	}
	content, err := h.Media.Bytes(ctx, ad.Asset)
	if err != nil {
		return "", err
	}
	if err := audit(ctx, h.Pool, actor, "meta_ad_creation_requested", map[string]any{"name": ad.Name, "daily_budget_cents": ad.DailyBudgetCents, "path": ad.Path, "asset_id": ad.Asset.ID}); err != nil {
		return "", err
	}
	campaign, err := h.buildAd(ctx, current.Token, settings, ad, content)
	if err != nil {
		if campaign != "" {
			// Do not leave half a campaign behind.
			if cleanup := h.meta.Delete(context.WithoutCancel(ctx), current.Token, "/"+campaign); cleanup != nil {
				h.Logger.Error("meta_partial_campaign_remains", "campaign_id", campaign, "error", cleanup)
			}
		}
		return "", err
	}
	return campaign, audit(context.WithoutCancel(ctx), h.Pool, actor, "meta_ad_created", map[string]any{"campaign_id": campaign, "name": ad.Name})
}

func (h *Hub) buildAd(ctx context.Context, token string, settings MetaSettings, ad NewAd, content []byte) (string, error) {
	account := "/" + settings.AdAccountID
	hash, err := h.meta.UploadImage(ctx, token, settings.AdAccountID, content)
	if err != nil {
		return "", err
	}
	campaign, err := h.meta.Create(ctx, token, account+"/campaigns", map[string]any{
		"name": ad.Name, "objective": "OUTCOME_SALES", "status": "PAUSED", "special_ad_categories": []string{}, "is_adset_budget_sharing_enabled": false,
	})
	if err != nil {
		return "", err
	}
	adSet, err := h.meta.Create(ctx, token, account+"/adsets", map[string]any{
		"name": ad.Name, "campaign_id": campaign, "status": "PAUSED", "daily_budget": ad.DailyBudgetCents, "billing_event": "IMPRESSIONS",
		"optimization_goal": "OFFSITE_CONVERSIONS", "bid_strategy": "LOWEST_COST_WITHOUT_CAP", "destination_type": "WEBSITE",
		"promoted_object": map[string]string{"pixel_id": settings.PixelID, "custom_event_type": "PURCHASE"},
		"targeting":       map[string]any{"geo_locations": map[string]any{"countries": []string{"AR"}}, "age_min": 18, "age_max": 65, "targeting_automation": map[string]int{"advantage_audience": 1}},
	})
	if err != nil {
		return campaign, err
	}
	link := h.StorefrontURL + ad.Path
	creative, err := h.meta.Create(ctx, token, account+"/adcreatives", map[string]any{
		"name": ad.Name, "url_tags": "utm_source=meta&utm_medium=paid&utm_campaign={{campaign.id}}&utm_content={{ad.id}}",
		"object_story_spec": map[string]any{"page_id": settings.PageID, "link_data": map[string]any{
			"link": link, "message": ad.Message, "name": ad.Headline, "image_hash": hash,
			"call_to_action": map[string]any{"type": "SHOP_NOW", "value": map[string]string{"link": link}},
		}},
	})
	if err != nil {
		return campaign, err
	}
	_, err = h.meta.Create(ctx, token, account+"/ads", map[string]any{"name": ad.Name, "adset_id": adSet, "creative": map[string]string{"creative_id": creative}, "status": "PAUSED"})
	return campaign, err
}

func within(value string, low, high int) bool {
	length := utf8.RuneCountInString(value)
	return length >= low && length <= high
}
