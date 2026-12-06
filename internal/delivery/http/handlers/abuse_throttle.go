package handlers

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	mailinfra "Selecto-Ecommerce/internal/infrastructure/email"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const (
	// Ten wrong passwords for one address within 15 minutes lock that address
	// for 15 minutes, on every instance, whatever IP the attempts come from.
	loginFailureLimit  = 10
	loginFailureWindow = 15 * time.Minute
	loginLockout       = 15 * time.Minute
	// A recipient receives at most one message of a template per minute and five per hour.
	mailPerMinute = 1
	mailPerHour   = 5
)

type execQueryRower interface {
	mailinfra.QueryRower
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// loginLockRemaining reports how long the address stays locked.
func loginLockRemaining(ctx context.Context, db mailinfra.QueryRower, email string) (time.Duration, error) {
	var seconds float64
	err := db.QueryRow(ctx, `SELECT COALESCE(MAX(EXTRACT(EPOCH FROM locked_until - NOW())), 0)
		FROM login_failures WHERE email=$1 AND locked_until > NOW()`, email).Scan(&seconds)
	return time.Duration(seconds * float64(time.Second)), err
}

// recordLoginFailure counts a failed attempt for an address, existing or not.
func recordLoginFailure(ctx context.Context, db execQueryRower, email string) error {
	_, err := db.Exec(ctx, `INSERT INTO login_failures (email, failures, window_started_at) VALUES ($1, 1, NOW())
		ON CONFLICT (email) DO UPDATE SET
		failures = CASE WHEN login_failures.window_started_at < NOW() - make_interval(secs => $2) THEN 1 ELSE login_failures.failures + 1 END,
		window_started_at = CASE WHEN login_failures.window_started_at < NOW() - make_interval(secs => $2) THEN NOW() ELSE login_failures.window_started_at END,
		locked_until = CASE WHEN login_failures.window_started_at >= NOW() - make_interval(secs => $2) AND login_failures.failures + 1 >= $3
			THEN NOW() + make_interval(secs => $4) ELSE login_failures.locked_until END`,
		email, loginFailureWindow.Seconds(), loginFailureLimit, loginLockout.Seconds())
	if err == nil && rand.IntN(100) == 0 {
		// Occasional cleanup keeps the table bounded without a dedicated job.
		_, err = db.Exec(ctx, `DELETE FROM login_failures WHERE window_started_at < NOW() - INTERVAL '1 day'
			AND (locked_until IS NULL OR locked_until < NOW())`)
	}
	return err
}

func clearLoginFailures(ctx context.Context, db execQueryRower, email string) error {
	_, err := db.Exec(ctx, "DELETE FROM login_failures WHERE email=$1", email)
	return err
}

var (
	dummyPasswordHash     []byte
	dummyPasswordHashOnce sync.Once
)

// spendPasswordCheck runs a bcrypt comparison against a fixed hash so that an
// unknown address takes as long to reject as a wrong password.
func spendPasswordCheck(password string) {
	dummyPasswordHashOnce.Do(func() {
		dummyPasswordHash, _ = bcrypt.GenerateFromPassword([]byte("selecto-timing-equalizer"), bcrypt.DefaultCost)
	})
	_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(password))
}

// recipientMailThrottled tells whether another message of the template to this
// address would exceed the per-recipient limit. Callers answer as usual and
// simply skip the message, so the limit reveals nothing.
func recipientMailThrottled(ctx context.Context, db mailinfra.QueryRower, recipient, template string) (bool, error) {
	var lastMinute, lastHour int
	err := db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE created_at > NOW() - INTERVAL '1 minute'), COUNT(*)
		FROM email_outbox WHERE lower(recipient)=lower($1) AND template=$2 AND created_at > NOW() - INTERVAL '1 hour'`,
		recipient, template).Scan(&lastMinute, &lastHour)
	return lastMinute >= mailPerMinute || lastHour >= mailPerHour, err
}
