package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/shared/utils"
)

func paidWebOrder(t *testing.T, hub *Hub, utm, agent string) int {
	t.Helper()
	ctx := context.Background()
	var id int
	err := hub.Pool.QueryRow(ctx, `WITH buyer AS (INSERT INTO users(email,password,role) VALUES('hub-buyer@selecto.test','x','user') ON CONFLICT(email) DO UPDATE SET role='user' RETURNING id),
	 item AS (INSERT INTO products(name,price,stock,active) VALUES('Hub web '||$1,1000,5,TRUE) RETURNING id),
	 created AS (INSERT INTO orders(user_id,status,payment_status,total,paid_at) SELECT id,'paid','paid',1000,NOW() FROM buyer RETURNING id),
	 line AS (INSERT INTO order_items(order_id,product_id,quantity,price,original_unit_price) SELECT created.id,item.id,1,1000,1000 FROM created,item)
	 SELECT id FROM created`, utm).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Pool.Exec(ctx, `INSERT INTO order_attribution(order_id,utm_source,utm_campaign,utm_content,fbp,client_ip,client_user_agent) VALUES($1,'meta',$2,'5550001','fb.1.1.1','200.1.1.1',$3)`, id, utm, agent); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMetaReportsBudgetsAndPurchases(t *testing.T) {
	hub, fake := lab(t)
	ctx := context.Background()
	today := time.Now().In(time.FixedZone("ART", -3*60*60)).Format(time.DateOnly)
	var events []map[string]any
	var sent url.Values
	fake.handle = func(method, path string, form url.Values) (int, any) {
		data := func(items ...any) (int, any) { return 200, map[string]any{"data": items} }
		switch {
		case path == "/oauth/access_token":
			return 200, map[string]any{"access_token": "meta-token", "expires_in": 5184000}
		case path == "/me":
			return 200, map[string]any{"id": "1234567", "name": "Marketing"}
		case path == "/me/adaccounts":
			return data(map[string]any{"id": "act_99999", "name": "Selecto Ads", "currency": "ARS", "timezone_name": "America/Argentina/Buenos_Aires"})
		case path == "/act_99999/insights":
			if !strings.Contains(form.Get("time_range"), today) {
				return data()
			}
			return data(map[string]any{"date_start": today, "ad_id": "5550001", "ad_name": "Foto", "adset_id": "4440001", "campaign_id": "3330001", "campaign_name": "Verano", "spend": "250.50", "impressions": "1000",
				"actions":       []any{map[string]any{"action_type": "purchase", "value": "2"}, map[string]any{"action_type": "omni_purchase", "value": "2"}, map[string]any{"action_type": "offsite_conversion.fb_pixel_purchase", "value": "2"}},
				"action_values": []any{map[string]any{"action_type": "omni_purchase", "value": "2000.00"}}})
		case path == "/7770001/events":
			var batch []map[string]any
			_ = json.Unmarshal([]byte(form.Get("data")), &batch)
			events = append(events, batch...)
			return 200, map[string]any{"events_received": len(batch)}
		case path == "/3330001" && method == http.MethodGet:
			return 200, map[string]any{"id": "3330001", "name": "Verano", "status": "ACTIVE", "daily_budget": "500000", "account_id": "99999"}
		case path == "/8880001" && method == http.MethodGet:
			return 200, map[string]any{"id": "8880001", "account_id": "11111", "status": "ACTIVE", "daily_budget": "500000"}
		case method == http.MethodPost:
			sent = form
			return 200, map[string]any{"success": true}
		}
		return data()
	}
	if err := connect(t, hub, Meta); err != nil {
		t.Fatal(err)
	}
	before := paidWebOrder(t, hub, "antes", "Mozilla")
	settings := MetaSettings{AdAccountID: "act_99999", PixelID: "7770001", PageID: "6660001", ServerEvents: true, MaxDailyBudgetCents: 800000}
	if _, err := hub.SaveMetaSettings(ctx, settings, "hub@selecto.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SaveMetaSettings(ctx, MetaSettings{AdAccountID: "act_11111"}, "hub@selecto.test"); !errors.Is(err, ErrOtherAdAccount) {
		t.Fatalf("a foreign account was accepted: %v", err)
	}
	// The date of a previous import only stays while the ad account is the same.
	for _, step := range []struct {
		previous string
		keeps    bool
	}{{"act_99999", true}, {"act_11111", false}} {
		if _, err := hub.Pool.Exec(ctx, `UPDATE integration_connections SET last_sync_at=NOW(),settings=jsonb_set(settings,'{ad_account_id}',to_jsonb($1::TEXT)) WHERE provider='meta'`, step.previous); err != nil {
			t.Fatal(err)
		}
		if _, err := hub.SaveMetaSettings(ctx, settings, "hub@selecto.test"); err != nil {
			t.Fatal(err)
		}
		var kept bool
		if err := hub.Pool.QueryRow(ctx, `SELECT last_sync_at IS NOT NULL FROM integration_connections WHERE provider='meta'`).Scan(&kept); err != nil || kept != step.keeps {
			t.Fatalf("after %s the import date kept=%v, want %v (%v)", step.previous, kept, step.keeps, err)
		}
	}
	_, _ = hub.Pool.Exec(ctx, `UPDATE orders SET paid_at=NOW()-INTERVAL '1 hour' WHERE id=$1`, before)
	order := paidWebOrder(t, hub, "3330001", "Mozilla/5.0")
	blocked := paidWebOrder(t, hub, "sin-datos", "")
	for range 2 {
		if err := hub.ReportPurchases(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(events) != 1 || events[0]["event_id"] != "purchase-"+utils.EncodeID(order) {
		t.Fatalf("events sent: %v (skipped order %d)", events, blocked)
	}
	user := events[0]["user_data"].(map[string]any)
	if user["em"] != nil || user["ph"] != nil || user["fbp"] != "fb.1.1.1" {
		t.Fatalf("customer data sent without permission: %v", user)
	}
	if err := hub.ForgetVisitors(ctx); err != nil {
		t.Fatal(err)
	}
	var address string
	_ = hub.Pool.QueryRow(ctx, `SELECT client_ip FROM order_attribution WHERE order_id=$1`, order).Scan(&address)
	if address != "" {
		t.Fatal("the visitor address was kept after the report")
	}

	if err := hub.SyncMeta(ctx); err != nil {
		t.Fatal(err)
	}
	report, err := postgres.ReportStore{Pool: hub.Pool}.Marketing(ctx, postgres.Range{From: time.Now().Add(-24 * time.Hour), To: time.Now().Add(24 * time.Hour)}, "act_99999")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Campaigns) != 1 || *report.Campaigns[0].MetaOrders != 2 || report.Campaigns[0].StoreOrders != 1 || report.Campaigns[0].Spend != 250.5 || report.Summary.Carts != nil {
		encoded, _ := json.Marshal(report)
		t.Fatalf("report: %s", encoded)
	}

	budget := func(value int64) *int64 { return &value }
	for name, test := range map[string]struct {
		change Change
		want   error
	}{
		"over the limit":     {Change{Kind: "campaign", ID: "3330001", DailyBudgetCents: budget(800001)}, ErrBudgetLimit},
		"foreign campaign":   {Change{Kind: "campaign", ID: "8880001", Status: "PAUSED"}, ErrOtherAdAccount},
		"changed meanwhile":  {Change{Kind: "campaign", ID: "3330001", DailyBudgetCents: budget(600000), ExpectedBudgetCents: budget(400000)}, ErrInvalidChange},
		"path in identifier": {Change{Kind: "campaign", ID: "3330001/ads", Status: "PAUSED"}, ErrInvalidChange},
		"delete":             {Change{Kind: "campaign", ID: "3330001", Status: "DELETED"}, ErrInvalidChange},
		"within the limit":   {Change{Kind: "campaign", ID: "3330001", DailyBudgetCents: budget(800000), ExpectedBudgetCents: budget(500000)}, nil},
	} {
		sent = nil
		if err := hub.ChangeCampaign(ctx, test.change, "hub@selecto.test"); !errors.Is(err, test.want) || (err == nil) != (sent != nil) {
			t.Fatalf("%s: %v, sent %v", name, err, sent)
		}
	}
}
