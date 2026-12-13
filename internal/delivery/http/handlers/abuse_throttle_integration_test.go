package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

func postJSON(handler gin.HandlerFunc, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		c.Request.Header.Set(key, value)
	}
	handler(c)
	return recorder
}

func TestLoginLocksAnAddressAfterRepeatedFailures(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	email := fmt.Sprintf("bruteforce-%d@selecto.test", time.Now().UnixNano())
	unknown := "unknown-" + email
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-password"), bcrypt.MinCost)
	if _, err := pool.Exec(ctx, "INSERT INTO users(email,password,role,email_verified_at) VALUES($1,$2,'user',NOW())", email, string(hash)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM login_failures WHERE starts_with(attempt_key, $1) OR starts_with(attempt_key, $2)", email+"|", unknown+"|")
		_, _ = pool.Exec(ctx, "DELETE FROM customer_refresh_sessions WHERE user_id=(SELECT id FROM users WHERE email=$1)", email)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE email=$1", email)
	})
	cfg := &config.Config{JWTSecret: "isolated-test-secret-not-production", JWTTTL: time.Hour}
	login := LoginHandler(&database.DB{Pool: pool}, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	attempt := func(address, password string) int {
		return postJSON(login, "/login", fmt.Sprintf(`{"email":%q,"password":%q}`, address, password), nil).Code
	}
	if code := attempt(email, "wrong-password"); code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d", code)
	}
	if code := attempt(email, "correct-password"); code != http.StatusOK {
		t.Fatalf("correct password = %d", code)
	}
	for i := 0; i < loginFailureLimit; i++ {
		if code := attempt(email, "wrong-password"); code != http.StatusUnauthorized {
			t.Fatalf("failure %d = %d", i+1, code)
		}
		if code := attempt(unknown, "wrong-password"); code != http.StatusUnauthorized {
			t.Fatalf("unknown address failure %d = %d, want the same 401", i+1, code)
		}
	}
	for _, address := range []string{email, unknown} {
		recorder := postJSON(login, "/login", fmt.Sprintf(`{"email":%q,"password":"correct-password"}`, address), nil)
		if recorder.Code != http.StatusTooManyRequests || recorder.Header().Get("Retry-After") == "" {
			t.Fatalf("locked %s = %d %v, want 429 with Retry-After", address, recorder.Code, recorder.Header())
		}
	}
	// The lockout belongs to the attacking network: the owner, from another
	// network, still signs in, and a correct password clears every lockout.
	fromOwner := func(password string) int {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/login", bytes.NewBufferString(fmt.Sprintf(`{"email":%q,"password":%q}`, email, password)))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.RemoteAddr = "198.51.100.7:4321"
		login(c)
		return recorder.Code
	}
	if code := fromOwner("correct-password"); code != http.StatusOK {
		t.Fatalf("owner from another network = %d, want 200", code)
	}
	if code := attempt(email, "correct-password"); code != http.StatusOK {
		t.Fatalf("after the owner signed in, attacking network = %d, want 200 (failures cleared)", code)
	}
}

func TestLoginLocksAnAddressAttackedFromManyNetworks(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	email := fmt.Sprintf("distributed-%d@selecto.test", time.Now().UnixNano())
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-password"), bcrypt.MinCost)
	if _, err := pool.Exec(ctx, "INSERT INTO users(email,password,role,email_verified_at) VALUES($1,$2,'admin',NOW())", email, string(hash)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM login_failures WHERE starts_with(attempt_key, $1)", email+"|")
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE email=$1", email)
	})
	cfg := &config.Config{JWTSecret: "isolated-test-secret-not-production", JWTTTL: time.Hour}
	login := LoginHandler(&database.DB{Pool: pool}, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	from := func(network int, password string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/login", bytes.NewBufferString(fmt.Sprintf(`{"email":%q,"password":%q}`, email, password)))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.RemoteAddr = fmt.Sprintf("203.0.%d.%d:4321", network/250, network%250+1)
		login(c)
		return recorder
	}
	// Each network stays below its own limit, so only the account-wide
	// counter can stop this attack.
	perNetwork := loginFailureLimit - 1
	for i := 0; i < accountFailureLimit; i++ {
		if code := from(i/perNetwork, "wrong-password").Code; code != http.StatusUnauthorized {
			t.Fatalf("failure %d = %d, want 401", i+1, code)
		}
	}
	recorder := from(500, "correct-password")
	if recorder.Code != http.StatusTooManyRequests || recorder.Header().Get("Retry-After") == "" {
		t.Fatalf("fresh network after a distributed attack = %d, want 429 with Retry-After", recorder.Code)
	}
	// A password reset lifts every lockout of the address.
	if err := clearLoginFailures(ctx, pool, email); err != nil {
		t.Fatal(err)
	}
	if code := from(500, "correct-password").Code; code != http.StatusOK {
		t.Fatalf("after clearing the failures = %d, want 200", code)
	}
}

func TestRegisterDoesNotRevealExistingAccountsAndMailsAreThrottled(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	db := &database.DB{Pool: pool}
	cfg := &config.Config{StorefrontURL: "http://localhost:5173", AdminURL: "http://localhost:5174"}
	email := fmt.Sprintf("existing-%d@selecto.test", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, "INSERT INTO users(email,password,role) VALUES($1,'unused','user')", email); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM email_outbox WHERE recipient=$1", email)
		_, _ = pool.Exec(ctx, "DELETE FROM account_tokens WHERE user_id=(SELECT id FROM users WHERE email=$1)", email)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE email=$1", email)
	})
	register := RegisterHandler(db, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	body := fmt.Sprintf(`{"email":%q,"password":"another-password","first_name":"Ada","last_name":"Lovelace","dni":"%d","street_address":"Calle","street_number":"1","postal_code":"1000","province":"Buenos Aires","locality":"CABA","phone_number":"1112345678"}`, email, 30000000+time.Now().UnixNano()%9000000)
	for i := 0; i < 2; i++ {
		recorder := postJSON(register, "/register", body, nil)
		var out map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &out)
		if recorder.Code != http.StatusOK || out["verification_required"] != true || out["message"] != "user created" {
			t.Fatalf("register existing address = %d %v, want the new-account answer", recorder.Code, out)
		}
	}
	forgot := ForgotPasswordHandler(db, cfg)
	for i := 0; i < 3; i++ {
		if code := postJSON(forgot, "/auth/password/forgot", fmt.Sprintf(`{"email":%q}`, email), nil).Code; code != http.StatusAccepted {
			t.Fatalf("forgot password = %d", code)
		}
	}
	counts := map[string]int{}
	rows, err := pool.Query(ctx, "SELECT template, COUNT(*) FROM email_outbox WHERE recipient=$1 GROUP BY template", email)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var template string
		var count int
		if err := rows.Scan(&template, &count); err != nil {
			t.Fatal(err)
		}
		counts[template] = count
	}
	if counts["account_exists"] != 1 || counts["password_reset"] != 1 {
		t.Fatalf("messages per template = %v, want one notice and one reset within a minute", counts)
	}
}

func TestWithdrawalMailNeverEchoesUnmatchedReference(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	email := fmt.Sprintf("withdrawal-%d@selecto.test", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM email_outbox WHERE recipient=$1", email)
		_, _ = pool.Exec(ctx, "DELETE FROM audit_logs WHERE actor_email=$1", email)
		_, _ = pool.Exec(ctx, "DELETE FROM consumer_withdrawal_requests WHERE customer_email=$1", email)
	})
	handler := PublicWithdrawalHandler(&database.DB{Pool: pool}, &config.Config{StorefrontURL: "http://localhost:5173"})
	for i := 0; i < 2; i++ {
		body := fmt.Sprintf(`{"order_reference":"Llame urgente al 0800 %d","email":%q}`, i, email)
		recorder := postJSON(handler, "/consumer/withdrawals", body, map[string]string{"Idempotency-Key": fmt.Sprintf("withdrawal-key-%d-%s", i, email)})
		if recorder.Code != http.StatusAccepted {
			t.Fatalf("withdrawal = %d %s", recorder.Code, recorder.Body.String())
		}
	}
	var mails int
	var reference string
	if err := pool.QueryRow(ctx, `SELECT COUNT(*), MAX(payload->>'order_reference') FROM email_outbox WHERE recipient=$1 AND template='withdrawal_ack'`, email).Scan(&mails, &reference); err != nil {
		t.Fatal(err)
	}
	if mails != 1 || reference == "" || bytes.Contains([]byte(reference), []byte("Llame")) {
		t.Fatalf("withdrawal mails = %d reference %q", mails, reference)
	}
}
