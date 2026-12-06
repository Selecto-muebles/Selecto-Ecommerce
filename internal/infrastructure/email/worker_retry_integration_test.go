package email

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/database"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFailedEmailKeepsRetryingForHoursBeforeGivingUp(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL required")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	key := fmt.Sprintf("retry-test:%d", time.Now().UnixNano())
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO email_outbox (event_key, recipient, template, payload, status, attempts)
		VALUES ($1, 'retry@selecto.test', 'order_created', '{}', 'processing', 5) RETURNING id`, key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM email_outbox WHERE id=$1", id)
	worker := NewWorker(&database.DB{Pool: pool}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Minute, 1)
	read := func() (string, float64) {
		var status string
		var delay float64
		if err := pool.QueryRow(ctx, "SELECT status, EXTRACT(EPOCH FROM next_attempt_at - NOW()) FROM email_outbox WHERE id=$1", id).Scan(&status, &delay); err != nil {
			t.Fatal(err)
		}
		return status, delay
	}
	worker.fail(ctx, id, errors.New("smtp down"))
	if status, delay := read(); status != "pending" || delay < 150 {
		t.Fatalf("after 5 attempts status=%s next in %.0fs, want pending and a longer backoff", status, delay)
	}
	if _, err := pool.Exec(ctx, "UPDATE email_outbox SET status='processing', attempts=9 WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	worker.fail(ctx, id, errors.New("smtp down"))
	if status, delay := read(); status != "pending" || delay < 2500 || delay > 3600 {
		t.Fatalf("after 9 attempts status=%s next in %.0fs", status, delay)
	}
	if _, err := pool.Exec(ctx, "UPDATE email_outbox SET status='processing', attempts=10 WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	worker.fail(ctx, id, errors.New("smtp down"))
	if status, _ := read(); status != "failed" {
		t.Fatalf("after 10 attempts status=%s, want failed", status)
	}
}
