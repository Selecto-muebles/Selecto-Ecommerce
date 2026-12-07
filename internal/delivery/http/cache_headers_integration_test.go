package http

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPublicCatalogIsCacheableAndSessionRoutesAreNot(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated TEST_DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	email := fmt.Sprintf("cache-admin-%d@test.invalid", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, "INSERT INTO users(email,password,role,email_verified_at) VALUES($1,'unused','admin',NOW())", email); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM users WHERE email=$1", email)
	cfg := &config.Config{JWTSecret: "isolated-test-secret-not-production", JWTTTL: time.Hour, RateLimitPerMinute: 1000, CORSAllowedOrigins: []string{"http://localhost:3000"}}
	router := SetupRouter(&database.DB{Pool: pool}, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	token, err := utils.GenerateTokenWithVersion(email, "admin", 0, cfg.JWTSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, authenticated bool) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if authenticated {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		router.ServeHTTP(recorder, request)
		return recorder
	}
	for _, path := range []string{"/products", "/categories", "/carousel-slides"} {
		recorder := get(path, false)
		if recorder.Code != http.StatusOK || recorder.Header().Get("Cache-Control") != "public, max-age=60, stale-while-revalidate=30" {
			t.Fatalf("%s = %d Cache-Control %q", path, recorder.Code, recorder.Header().Get("Cache-Control"))
		}
	}
	if got := get("/store-settings", false).Header().Get("Cache-Control"); got != "public, max-age=60" {
		t.Fatalf("/store-settings Cache-Control = %q", got)
	}
	for _, path := range []string{"/admin/categories", "/admin/carousel-slides", "/admin/store-settings", "/my-orders", "/admin/orders", "/me"} {
		recorder := get(path, true)
		if cache := recorder.Header().Get("Cache-Control"); strings.Contains(cache, "public") || cache == "" {
			t.Fatalf("%s (%d) is cacheable by shared caches: %q", path, recorder.Code, cache)
		}
	}
	if cache := get("/my-orders", false).Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("unauthenticated session route Cache-Control = %q", cache)
	}
}
