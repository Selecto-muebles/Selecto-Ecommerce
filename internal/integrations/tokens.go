package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/mercadolibre"
	"Selecto-Ecommerce/internal/infrastructure/metaads"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	mercadoLibreRenewal = 2 * time.Hour
	metaRenewal         = 30 * 24 * time.Hour
)

type execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func audit(ctx context.Context, db execer, actor, action string, metadata map[string]any) error {
	body, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, "INSERT INTO audit_logs(actor_email,action,entity_type,entity_id,metadata) VALUES($1,$2,'integration',1,$3)", actor, action, string(body))
	return err
}

// session is a usable credential for one synchronization.
type session struct {
	Token     string
	AccountID string
	Settings  json.RawMessage
	State     json.RawMessage
}

// open returns a valid token, renewing it when it is close to expiring. The row
// lock makes a single process renew: Mercado Libre's renewal key works once, and
// using it twice cuts the connection.
func (h *Hub) open(ctx context.Context, provider string) (session, error) {
	if !h.Configured(provider) {
		return session{}, ErrNotConfigured
	}
	// Losing the answer of a renewal loses the account: the request that
	// triggered it cannot cancel it halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
	defer cancel()
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return session{}, err
	}
	defer tx.Rollback(ctx)
	var out session
	var status string
	var access, refresh []byte
	var expires time.Time
	err = tx.QueryRow(ctx, `SELECT status,external_id,encrypted_access,encrypted_refresh,expires_at,settings,sync_state FROM integration_connections WHERE provider=$1 FOR UPDATE`, provider).
		Scan(&status, &out.AccountID, &access, &refresh, &expires, &out.Settings, &out.State)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != statusConnected) {
		return session{}, ErrNotConnected
	}
	if err != nil {
		return session{}, err
	}
	if out.Token, err = h.vault.open(provider, access); err != nil {
		return session{}, err
	}
	left := expires.Sub(h.now())
	if (provider == MercadoLibre && left > mercadoLibreRenewal) || (provider == Meta && left > metaRenewal) {
		return out, nil
	}
	if provider == Meta {
		token, err := h.meta.Extend(ctx, out.Token)
		if err != nil {
			if errors.Is(err, metaads.ErrGrantLost) || left <= 0 {
				return session{}, h.lose(ctx, tx, provider)
			}
			// Still valid: try again on the next run.
			return out, nil
		}
		return h.renewed(ctx, tx, provider, out, token.AccessToken, "", token.ExpiresIn)
	}
	renewal, err := h.vault.open(provider, refresh)
	if err != nil {
		return session{}, err
	}
	token, err := h.ml.Refresh(ctx, renewal)
	if errors.Is(err, mercadolibre.ErrGrantLost) {
		return session{}, h.lose(ctx, tx, provider)
	}
	if err != nil {
		if left > time.Minute {
			return out, nil
		}
		return session{}, err
	}
	return h.renewed(ctx, tx, provider, out, token.AccessToken, token.RefreshToken, token.ExpiresIn)
}

func (h *Hub) renewed(ctx context.Context, tx pgx.Tx, provider string, out session, access, refresh string, lifetime int64) (session, error) {
	sealedAccess, err := h.vault.seal(provider, access)
	if err != nil {
		return session{}, err
	}
	var sealedRefresh []byte
	if refresh != "" {
		if sealedRefresh, err = h.vault.seal(provider, refresh); err != nil {
			return session{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE integration_connections SET encrypted_access=$2,encrypted_refresh=$3,expires_at=NOW()+make_interval(secs=>$4),updated_at=NOW() WHERE provider=$1`,
		provider, sealedAccess, sealedRefresh, lifetime); err != nil {
		return session{}, err
	}
	out.Token = access
	return out, tx.Commit(ctx)
}

func (h *Hub) lose(ctx context.Context, tx pgx.Tx, provider string) error {
	if _, err := tx.Exec(ctx, `UPDATE integration_connections SET status='reconnect',last_error='La cuenta dejó de autorizar el acceso. Hay que conectarla de nuevo.',updated_at=NOW() WHERE provider=$1`, provider); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.Logger.Error("integration_needs_reconnection", "provider", provider)
	return ErrNotConnected
}

// finish records the outcome of a run. A lost grant asks for reconnection.
func (h *Hub) finish(ctx context.Context, provider string, state any, runErr error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if errors.Is(runErr, mercadolibre.ErrGrantLost) || errors.Is(runErr, metaads.ErrGrantLost) {
		_, err = h.Pool.Exec(ctx, `UPDATE integration_connections SET status='reconnect',sync_state=$2,last_error='La cuenta dejó de autorizar el acceso. Hay que conectarla de nuevo.',updated_at=NOW() WHERE provider=$1`, provider, encoded)
		return errors.Join(runErr, err)
	}
	if runErr != nil {
		_, err = h.Pool.Exec(ctx, `UPDATE integration_connections SET sync_state=$2,last_error='La última actualización no terminó. Se reintenta sola.',updated_at=NOW() WHERE provider=$1`, provider, encoded)
		return errors.Join(runErr, err)
	}
	_, err = h.Pool.Exec(ctx, `UPDATE integration_connections SET sync_state=$2,last_sync_at=NOW(),last_error='',updated_at=NOW() WHERE provider=$1`, provider, encoded)
	return err
}

// exclusive runs one synchronization per provider at a time.
func (h *Hub) exclusive(ctx context.Context, provider string, run func() error) error {
	connection, err := h.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer connection.Release()
	var locked bool
	if err := connection.QueryRow(ctx, `SELECT pg_try_advisory_lock(731402100,hashtext($1))`, provider).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return ErrBusy
	}
	defer func() {
		_, _ = connection.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(731402100,hashtext($1))`, provider)
	}()
	return run()
}
