package metaads

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
)

type Account struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
	TimeZone string `json:"timezone_name"`
	Status   int    `json:"account_status"`
}

type Named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (c *Client) Me(ctx context.Context, token string) (Named, error) {
	var me Named
	err := c.Get(ctx, token, "/me", url.Values{"fields": {"id,name"}}, &me)
	return me, err
}

func (c *Client) Accounts(ctx context.Context, token string) ([]Account, error) {
	return All[Account](ctx, c, token, "/me/adaccounts", url.Values{"fields": {"id,name,currency,timezone_name,account_status"}, "limit": {"100"}})
}

func (c *Client) Pixels(ctx context.Context, token, account string) ([]Named, error) {
	return All[Named](ctx, c, token, "/"+account+"/adspixels", url.Values{"fields": {"id,name"}, "limit": {"100"}})
}

func (c *Client) Pages(ctx context.Context, token, account string) ([]Named, error) {
	return All[Named](ctx, c, token, "/"+account+"/promote_pages", url.Values{"fields": {"id,name"}, "limit": {"100"}})
}

type Action struct {
	Type  string `json:"action_type"`
	Value string `json:"value"`
}

type Insight struct {
	Day          string   `json:"date_start"`
	AdID         string   `json:"ad_id"`
	AdName       string   `json:"ad_name"`
	AdSetID      string   `json:"adset_id"`
	CampaignID   string   `json:"campaign_id"`
	CampaignName string   `json:"campaign_name"`
	Currency     string   `json:"account_currency"`
	Spend        string   `json:"spend"`
	Impressions  string   `json:"impressions"`
	Clicks       string   `json:"inline_link_clicks"`
	Actions      []Action `json:"actions"`
	ActionValues []Action `json:"action_values"`
}

// Meta reports one event under several names. The first name present is used,
// never the sum: adding them would count each sale up to three times.
var (
	LandingViews = []string{"omni_landing_page_view", "landing_page_view"}
	ProductViews = []string{"omni_view_content", "offsite_conversion.fb_pixel_view_content", "view_content"}
	Carts        = []string{"omni_add_to_cart", "offsite_conversion.fb_pixel_add_to_cart", "add_to_cart"}
	Checkouts    = []string{"omni_initiated_checkout", "offsite_conversion.fb_pixel_initiate_checkout", "initiate_checkout"}
	Purchases    = []string{"omni_purchase", "offsite_conversion.fb_pixel_purchase", "purchase"}
)

// FirstAction returns nil when Meta did not report the event at all.
func FirstAction(actions []Action, names []string) *float64 {
	for _, name := range names {
		for _, action := range actions {
			if action.Type != name {
				continue
			}
			if value, err := strconv.ParseFloat(action.Value, 64); err == nil {
				return &value
			}
		}
	}
	return nil
}

func (c *Client) Insights(ctx context.Context, token, account, since, until string) ([]Insight, error) {
	window, _ := json.Marshal(map[string]string{"since": since, "until": until})
	return All[Insight](ctx, c, token, "/"+account+"/insights", url.Values{
		"level": {"ad"}, "time_increment": {"1"}, "time_range": {string(window)}, "limit": {"200"}, "use_unified_attribution_setting": {"true"},
		"fields": {"ad_id,ad_name,adset_id,campaign_id,campaign_name,account_currency,spend,impressions,inline_link_clicks,actions,action_values"},
	})
}

// Entity is a campaign, an ad set or an ad. Budgets are strings in cents.
type Entity struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	EffectiveStatus string `json:"effective_status"`
	DailyBudget     string `json:"daily_budget"`
	LifetimeBudget  string `json:"lifetime_budget"`
	CampaignID      string `json:"campaign_id"`
	AccountID       string `json:"account_id"`
	Creative        struct {
		ThumbnailURL string `json:"thumbnail_url"`
	} `json:"creative"`
}

func (c *Client) Campaigns(ctx context.Context, token, account string) ([]Entity, error) {
	return All[Entity](ctx, c, token, "/"+account+"/campaigns", url.Values{"fields": {"id,name,status,effective_status,daily_budget,lifetime_budget"}, "limit": {"100"}})
}

func (c *Client) AdSets(ctx context.Context, token, account string) ([]Entity, error) {
	return All[Entity](ctx, c, token, "/"+account+"/adsets", url.Values{"fields": {"id,name,status,effective_status,daily_budget,lifetime_budget,campaign_id"}, "limit": {"100"}})
}

func (c *Client) Ads(ctx context.Context, token, account string) ([]Entity, error) {
	return All[Entity](ctx, c, token, "/"+account+"/ads", url.Values{"fields": {"id,name,status,effective_status,campaign_id,creative{thumbnail_url}"}, "limit": {"100"}})
}

// Entity reads one campaign, ad set or ad with the account that owns it.
func (c *Client) Entity(ctx context.Context, token, id, kind string) (Entity, error) {
	fields := "id,name,status,effective_status,account_id"
	if kind != "ad" {
		fields += ",daily_budget,lifetime_budget"
	}
	var entity Entity
	err := c.Get(ctx, token, "/"+id, url.Values{"fields": {fields}}, &entity)
	return entity, err
}

func (c *Client) Update(ctx context.Context, token, id string, values url.Values) error {
	var result struct {
		Success bool `json:"success"`
	}
	if err := c.Post(ctx, token, "/"+id, values, &result); err != nil {
		return err
	}
	if !result.Success {
		return errors.New("meta did not confirm the change")
	}
	return nil
}

func (c *Client) Create(ctx context.Context, token, path string, fields map[string]any) (string, error) {
	values := url.Values{}
	for key, value := range fields {
		if text, ok := value.(string); ok {
			values.Set(key, text)
			continue
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		values.Set(key, string(encoded))
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := c.Post(ctx, token, path, values, &created); err != nil {
		return "", err
	}
	if created.ID == "" {
		return "", errors.New("meta returned no identifier")
	}
	return created.ID, nil
}

func (c *Client) UploadImage(ctx context.Context, token, account string, content []byte) (string, error) {
	var result struct {
		Images map[string]struct {
			Hash string `json:"hash"`
		} `json:"images"`
	}
	if err := c.Post(ctx, token, "/"+account+"/adimages", url.Values{"bytes": {base64.StdEncoding.EncodeToString(content)}}, &result); err != nil {
		return "", err
	}
	for _, image := range result.Images {
		if image.Hash != "" {
			return image.Hash, nil
		}
	}
	return "", errors.New("meta returned no image")
}

// SendEvents reports server events to the pixel.
func (c *Client) SendEvents(ctx context.Context, token, pixel string, events []map[string]any) error {
	data, err := json.Marshal(events)
	if err != nil {
		return err
	}
	return c.Post(ctx, token, "/"+pixel+"/events", url.Values{"data": {string(data)}}, &struct{}{})
}
