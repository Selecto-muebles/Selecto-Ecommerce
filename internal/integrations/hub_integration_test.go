package integrations

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/repository/postgres"

	"github.com/jackc/pgx/v5/pgxpool"
)

// provider answers like Mercado Libre and Meta and records what it received.
type provider struct {
	*httptest.Server
	mu       sync.Mutex
	handle   func(method, path string, form url.Values) (int, any)
	requests []string
}

func lab(t *testing.T) (*Hub, *provider) {
	t.Helper()
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("set TEST_DATABASE_URL to run integration tests")
	}
	pool, err := pgxpool.New(context.Background(), os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	fake := &provider{}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.requests = append(fake.requests, r.Method+" "+r.URL.Path)
		if strings.Contains(r.URL.RawQuery, "access_token") {
			t.Errorf("a token travelled in the address: %s", r.URL.Path)
		}
		code, body := fake.handle(r.Method, r.URL.Path, r.Form)
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}))
	clean := func() {
		for _, table := range []string{"integration_connections", "integration_oauth_states", "ml_orders", "ml_shipments", "ml_listing_links", "meta_insights_daily"} {
			_, _ = pool.Exec(context.Background(), "DELETE FROM "+table)
		}
		_, _ = pool.Exec(context.Background(), "DELETE FROM audit_logs WHERE actor_email='hub@selecto.test'")
		_, _ = pool.Exec(context.Background(), "DELETE FROM orders WHERE user_id IN (SELECT id FROM users WHERE email='hub-buyer@selecto.test')")
		_, _ = pool.Exec(context.Background(), "DELETE FROM users WHERE email='hub-buyer@selecto.test'")
		_, _ = pool.Exec(context.Background(), "DELETE FROM products WHERE name LIKE 'Hub %'")
	}
	clean()
	t.Cleanup(func() { clean(); fake.Close(); pool.Close() })
	app := config.OAuthApp{ClientID: "app", ClientSecret: "app-secret", RedirectURL: "https://api.test/callback"}
	cfg := &config.Config{StorefrontURL: "https://tienda.test", Integrations: config.IntegrationsConfig{
		EncryptionKey: base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))), MercadoLibre: app, Meta: app,
		MercadoLibreAPI: fake.URL, MercadoLibreLogin: "https://ml.test/authorization", MetaGraph: fake.URL, MetaLogin: "https://meta.test/oauth",
	}}
	return New(pool, cfg, postgres.MediaRepository{Pool: pool}, slog.New(slog.NewTextHandler(io.Discard, nil))), fake
}

func connect(t *testing.T, hub *Hub, name string) error {
	t.Helper()
	target, err := hub.Start(context.Background(), name, "hub@selecto.test")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(target)
	return hub.Complete(context.Background(), name, "one-time-code", parsed.Query().Get("state"))
}

func mlToken(user int, number int) map[string]any {
	return map[string]any{"access_token": fmt.Sprintf("access-%d", number), "refresh_token": fmt.Sprintf("refresh-%d", number), "expires_in": 21600, "user_id": user}
}

func TestMercadoLibreConnectionIsEncryptedSingleUseAndBoundToOneSeller(t *testing.T) {
	hub, fake := lab(t)
	ctx := context.Background()
	seller := 777
	fake.handle = func(_, path string, _ url.Values) (int, any) {
		if path == "/users/me" {
			return 200, map[string]any{"nickname": "SELECTO"}
		}
		return 200, mlToken(seller, 1)
	}
	target, _ := hub.Start(ctx, MercadoLibre, "hub@selecto.test")
	parsed, _ := url.Parse(target)
	state := parsed.Query().Get("state")
	if err := hub.Complete(ctx, Meta, "one-time-code", state); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("a state worked for another provider: %v", err)
	}
	if err := hub.Complete(ctx, MercadoLibre, "one-time-code", state); err != nil {
		t.Fatal(err)
	}
	if err := hub.Complete(ctx, MercadoLibre, "one-time-code", state); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("a state worked twice: %v", err)
	}
	var stored string
	if err := hub.Pool.QueryRow(ctx, `SELECT ROW_TO_JSON(c)::TEXT||ENCODE(encrypted_access,'escape')||ENCODE(encrypted_refresh,'escape') FROM integration_connections c`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "access-1") || strings.Contains(stored, "refresh-1") {
		t.Fatal("credentials stored in plain text")
	}
	seller = 888
	if err := connect(t, hub, MercadoLibre); !errors.Is(err, ErrOtherAccount) {
		t.Fatalf("another seller replaced the connected one: %v", err)
	}
	connection, _ := hub.Connection(ctx, MercadoLibre)
	if connection.AccountID != "777" || connection.AccountName != "SELECTO" || connection.Status != "connected" {
		t.Fatalf("connection: %+v", connection)
	}
}

func TestMercadoLibreRenewalHappensOnceEvenWithConcurrentReaders(t *testing.T) {
	hub, fake := lab(t)
	ctx := context.Background()
	renewals := 0
	fake.handle = func(_, path string, form url.Values) (int, any) {
		if path == "/users/me" {
			return 200, map[string]any{}
		}
		if form.Get("grant_type") == "refresh_token" {
			renewals++
			if form.Get("refresh_token") != fmt.Sprintf("refresh-%d", renewals) {
				return 400, map[string]any{"error": "invalid_grant"}
			}
		}
		return 200, mlToken(777, renewals+1)
	}
	if err := connect(t, hub, MercadoLibre); err != nil {
		t.Fatal(err)
	}
	_, _ = hub.Pool.Exec(ctx, `UPDATE integration_connections SET expires_at=NOW()+INTERVAL '10 minutes'`)
	var group sync.WaitGroup
	for range 6 {
		group.Go(func() {
			if current, err := hub.open(ctx, MercadoLibre); err != nil || current.Token != "access-2" {
				t.Errorf("token %q, error %v", current.Token, err)
			}
		})
	}
	group.Wait()
	if renewals != 1 {
		t.Fatalf("renewed %d times", renewals)
	}
	// A renewal key already spent asks for a reconnection instead of retrying.
	_, _ = hub.Pool.Exec(ctx, `UPDATE integration_connections SET expires_at=NOW()`)
	renewals = 5
	if _, err := hub.open(ctx, MercadoLibre); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("spent key: %v", err)
	}
	if connection, _ := hub.Connection(ctx, MercadoLibre); connection.Status != "reconnect" {
		t.Fatalf("status %s", connection.Status)
	}
}

func TestMercadoLibreSalesReachTheReportWithTheirRealCosts(t *testing.T) {
	hub, fake := lab(t)
	ctx := context.Background()
	now := time.Now().UTC()
	var product int
	if err := hub.Pool.QueryRow(ctx, `INSERT INTO products(name,price,stock,active,sku) VALUES('Hub cajón',100,5,TRUE,'HUB-1') RETURNING id`).Scan(&product); err != nil {
		t.Fatal(err)
	}
	store := postgres.ReportStore{Pool: hub.Pool}
	if _, err := store.SetCost(ctx, product, 30000, "hub@selecto.test"); err != nil {
		t.Fatal(err)
	}
	line := func(item, sku string, quantity int, price float64, fee any) map[string]any {
		return map[string]any{"item": map[string]any{"id": item, "title": "Publicación " + item, "seller_sku": sku}, "quantity": quantity, "unit_price": price, "sale_fee": fee}
	}
	order := func(id int, status string, total float64, lines ...any) map[string]any {
		return map[string]any{"id": id, "status": status, "date_created": now.Add(-time.Hour), "date_closed": now.Add(-time.Hour), "total_amount": total, "currency_id": "ARS", "shipping": map[string]any{"id": 900}, "order_items": lines}
	}
	second := "paid"
	fake.handle = func(method, path string, form url.Values) (int, any) {
		if method != http.MethodGet && path != "/oauth/token" {
			t.Errorf("the integration wrote to Mercado Libre: %s %s", method, path)
		}
		switch {
		case path == "/oauth/token":
			return 200, mlToken(777, 1)
		case path == "/orders/search":
			if form.Get("seller") != "777" {
				t.Errorf("wrong seller %q", form.Get("seller"))
			}
			if form.Get("order.date_created.from") != "" {
				return 200, map[string]any{"results": []any{}, "paging": map[string]any{"total": 0}}
			}
			return 200, map[string]any{"paging": map[string]any{"total": 3}, "results": []any{
				order(11000001, "paid", 2000, line("MLA10001", "hub-1", 2, 1000, 130.5)), order(11000002, second, 500, line("MLA10002", "", 1, 500, 60)), order(11000003, "cancelled", 9999, line("MLA10001", "HUB-1", 1, 9999, 1)),
			}}
		case path == "/orders/11000001":
			return 200, order(11000001, "paid", 2000, line("MLA10001", "hub-1", 2, 1000, 130.5))
		case path == "/orders/11000002":
			return 200, order(11000002, "cancelled", 500, line("MLA10002", "", 1, 500, 60))
		case path == "/shipments/900/costs":
			return 200, map[string]any{"senders": []any{map[string]any{"cost": 300}}}
		}
		return 200, map[string]any{}
	}
	if err := connect(t, hub, MercadoLibre); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := hub.SyncMercadoLibre(ctx); err != nil {
			t.Fatal(err)
		}
	}
	day := now.Add(-time.Hour)
	period := postgres.Range{From: day.Add(-24 * time.Hour), To: day.Add(24 * time.Hour)}
	report, err := store.Channels(ctx, period, "777")
	if err != nil {
		t.Fatal(err)
	}
	ml := report.MercadoLibre
	// 2 × 130.50 + 60 of fees; both orders share one shipment of 300.
	if ml.Orders != 2 || ml.Units != 3 || ml.Sales != 2500 || *ml.Fees != 321 || *ml.Shipping != 300 || *ml.Net != 1879 || *ml.Cost != 600 || ml.UnitsWithoutCost != 1 {
		encoded, _ := json.Marshal(ml)
		t.Fatalf("report: %s", encoded)
	}
	listings, err := store.Listings(ctx, "777")
	if err != nil || len(listings) != 2 || listings[0].ItemID != "MLA10002" || listings[0].ProductID != "" || listings[1].LinkedBy != "sku" {
		t.Fatalf("listings: %+v %v", listings, err)
	}
	if err := store.LinkListing(ctx, "MLA10002", "", product, "hub@selecto.test"); err != nil {
		t.Fatal(err)
	}
	if report, _ = store.Channels(ctx, period, "777"); report.MercadoLibre.UnitsWithoutCost != 0 || len(report.Products) < 1 {
		t.Fatalf("manual link ignored: %+v", report.MercadoLibre)
	}
	// A sale cancelled later stops counting, although searches no longer list it.
	_, _ = hub.Pool.Exec(ctx, `UPDATE ml_orders SET checked_at=NOW()-INTERVAL '2 days'`)
	fake.mu.Lock()
	previous := fake.handle
	fake.handle = func(method, path string, form url.Values) (int, any) {
		if path == "/orders/search" {
			return 200, map[string]any{"results": []any{}, "paging": map[string]any{"total": 0}}
		}
		return previous(method, path, form)
	}
	fake.mu.Unlock()
	if err := hub.SyncMercadoLibre(ctx); err != nil {
		t.Fatal(err)
	}
	if report, _ = store.Channels(ctx, period, "777"); report.MercadoLibre.Sales != 2000 {
		t.Fatalf("a cancelled sale still counts: %v", report.MercadoLibre.Sales)
	}
	if report, _ = store.Channels(ctx, period, ""); report.MercadoLibre.Orders != 0 || report.MercadoLibre.Net != nil {
		t.Fatalf("sales shown without a connected account: %+v", report.MercadoLibre)
	}
}
