package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

func TestAdminTokenLastsEightHoursAndLogoutRevokesIt(t *testing.T) {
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
	email := fmt.Sprintf("logout-admin-%d@test.invalid", time.Now().UnixNano())
	hash, _ := bcrypt.GenerateFromPassword([]byte("admin-test-password"), bcrypt.MinCost)
	if _, err := pool.Exec(ctx, "INSERT INTO users(email,password,role,email_verified_at) VALUES($1,$2,'admin',NOW())", email, string(hash)); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM audit_logs WHERE actor_email=$1", email)
	defer pool.Exec(ctx, "DELETE FROM users WHERE email=$1", email)
	cfg := &config.Config{JWTSecret: "isolated-test-secret-not-production", JWTTTL: 72 * time.Hour, RateLimitPerMinute: 1000, CORSAllowedOrigins: []string{"http://localhost:3000"}}
	router := SetupRouter(&database.DB{Pool: pool}, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	do := func(method, path, token, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		router.ServeHTTP(recorder, request)
		return recorder
	}
	login := do(http.MethodPost, "/login", "", fmt.Sprintf(`{"email":%q,"password":"admin-test-password"}`, email))
	var session struct{ Token string }
	if login.Code != http.StatusOK || json.Unmarshal(login.Body.Bytes(), &session) != nil {
		t.Fatalf("admin login = %d %s", login.Code, login.Body.String())
	}
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(session.Token, claims); err != nil {
		t.Fatal(err)
	}
	lifetime := time.Duration(claims["exp"].(float64)-claims["iat"].(float64)) * time.Second
	if lifetime != 8*time.Hour {
		t.Fatalf("admin token lifetime = %v, want 8h even with JWT_TTL=72h", lifetime)
	}
	if me := do(http.MethodGet, "/admin/me", session.Token, ""); me.Code != http.StatusOK {
		t.Fatalf("/admin/me before logout = %d", me.Code)
	}
	if logout := do(http.MethodPost, "/admin/auth/logout", session.Token, ""); logout.Code != http.StatusNoContent {
		t.Fatalf("admin logout = %d %s", logout.Code, logout.Body.String())
	}
	if me := do(http.MethodGet, "/admin/me", session.Token, ""); me.Code != http.StatusUnauthorized {
		t.Fatalf("/admin/me after logout = %d, want 401", me.Code)
	}
}
