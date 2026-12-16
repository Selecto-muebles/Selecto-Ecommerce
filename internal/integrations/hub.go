package integrations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/mercadolibre"
	"Selecto-Ecommerce/internal/infrastructure/metaads"
	"Selecto-Ecommerce/internal/repository/postgres"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	MercadoLibre = "mercadolibre"
	Meta         = "meta"

	statusConnected = "connected"
	statusReconnect = "reconnect"
)

var (
	ErrNotConfigured = errors.New("integration is not configured")
	ErrNotConnected  = errors.New("integration is not connected")
	ErrOtherAccount  = errors.New("a different account is already connected")
	ErrInvalidState  = errors.New("expired or invalid authorization")
	ErrBusy          = errors.New("a synchronization is already running")
)

type Hub struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
	Media  postgres.MediaRepository
	// StorefrontURL builds the addresses sent to Meta.
	StorefrontURL string

	apps  config.IntegrationsConfig
	vault vault
	ml    *mercadolibre.Client
	meta  *metaads.Client
	now   func() time.Time
}

func New(pool *pgxpool.Pool, cfg *config.Config, library postgres.MediaRepository, logger *slog.Logger) *Hub {
	apps := cfg.Integrations
	hub := &Hub{Pool: pool, Logger: logger, Media: library, StorefrontURL: cfg.StorefrontURL, apps: apps, now: time.Now}
	client := &http.Client{Timeout: 25 * time.Second}
	hub.ml = &mercadolibre.Client{API: apps.MercadoLibreAPI, Login: apps.MercadoLibreLogin, ClientID: apps.MercadoLibre.ClientID,
		ClientSecret: apps.MercadoLibre.ClientSecret, RedirectURL: apps.MercadoLibre.RedirectURL, HTTP: client}
	hub.meta = &metaads.Client{Graph: apps.MetaGraph, Login: apps.MetaLogin, AppID: apps.Meta.ClientID, AppSecret: apps.Meta.ClientSecret,
		RedirectURL: apps.Meta.RedirectURL, HTTP: client}
	if apps.MercadoLibre.Configured() || apps.Meta.Configured() {
		var err error
		if hub.vault, err = newVault(apps.EncryptionKey); err != nil {
			// Validate already rejects this configuration at startup.
			hub.apps.MercadoLibre, hub.apps.Meta = config.OAuthApp{}, config.OAuthApp{}
		}
	}
	return hub
}

func (h *Hub) Configured(provider string) bool {
	switch provider {
	case MercadoLibre:
		return h.apps.MercadoLibre.Configured()
	case Meta:
		return h.apps.Meta.Configured()
	}
	return false
}

// Connection is what the admin can see. Credentials never leave this package.
type Connection struct {
	Provider    string          `json:"provider"`
	Configured  bool            `json:"configured"`
	Status      string          `json:"status"`
	AccountID   string          `json:"account_id,omitempty"`
	AccountName string          `json:"account_name,omitempty"`
	ExpiresAt   *time.Time      `json:"expires_at,omitempty"`
	ConnectedAt *time.Time      `json:"connected_at,omitempty"`
	LastSyncAt  *time.Time      `json:"last_sync_at,omitempty"`
	LastError   string          `json:"last_error,omitempty"`
	Settings    json.RawMessage `json:"settings,omitempty"`
}

func (h *Hub) Connection(ctx context.Context, provider string) (Connection, error) {
	out := Connection{Provider: provider, Configured: h.Configured(provider), Status: "disconnected"}
	var expires, connected time.Time
	err := h.Pool.QueryRow(ctx, `SELECT status,external_id,account_name,expires_at,connected_at,last_sync_at,last_error,settings FROM integration_connections WHERE provider=$1`, provider).
		Scan(&out.Status, &out.AccountID, &out.AccountName, &expires, &connected, &out.LastSyncAt, &out.LastError, &out.Settings)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	out.ConnectedAt = &connected
	if provider == Meta {
		// Mercado Libre renews itself; Meta may need the person again.
		out.ExpiresAt = &expires
	}
	return out, err
}

func stateHash(state string) string {
	digest := sha256.Sum256([]byte(state))
	return hex.EncodeToString(digest[:])
}

// Start returns the provider's page where the account owner authorizes.
func (h *Hub) Start(ctx context.Context, provider, actor string) (string, error) {
	if !h.Configured(provider) {
		return "", ErrNotConfigured
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	state := base64.RawURLEncoding.EncodeToString(random)
	if _, err := h.Pool.Exec(ctx, `WITH expired AS (DELETE FROM integration_oauth_states WHERE expires_at<NOW())
	 INSERT INTO integration_oauth_states(state_hash,provider,actor_email,expires_at) VALUES($1,$2,$3,NOW()+INTERVAL '30 minutes')`, stateHash(state), provider, actor); err != nil {
		return "", err
	}
	if provider == MercadoLibre {
		return h.ml.AuthorizationURL(state), nil
	}
	return h.meta.AuthorizationURL(state), nil
}

// Complete finishes the authorization. The state works once.
func (h *Hub) Complete(ctx context.Context, provider, code, state string) error {
	if !h.Configured(provider) {
		return ErrNotConfigured
	}
	if len(state) != 43 || len(code) < 8 || len(code) > 4096 {
		return ErrInvalidState
	}
	var actor string
	err := h.Pool.QueryRow(ctx, `DELETE FROM integration_oauth_states WHERE state_hash=$1 AND provider=$2 AND expires_at>NOW() RETURNING actor_email`, stateHash(state), provider).Scan(&actor)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidState
	}
	if err != nil {
		return err
	}
	var account, name, access, refresh string
	var lifetime int64
	if provider == MercadoLibre {
		token, err := h.ml.Exchange(ctx, code)
		if err != nil {
			return err
		}
		account, access, refresh, lifetime = strconv.FormatInt(token.UserID, 10), token.AccessToken, token.RefreshToken, token.ExpiresIn
		if name, err = h.ml.Nickname(ctx, access); err != nil {
			h.Logger.Warn("integration_account_name_unavailable", "provider", provider, "error", err)
		}
	} else {
		token, err := h.meta.Exchange(ctx, code)
		if err != nil {
			return err
		}
		me, err := h.meta.Me(ctx, token.AccessToken)
		if err != nil {
			return err
		}
		account, name, access, lifetime = me.ID, me.Name, token.AccessToken, token.ExpiresIn
	}
	return h.save(ctx, provider, actor, account, name, access, refresh, lifetime)
}

func (h *Hub) save(ctx context.Context, provider, actor, account, name, access, refresh string, lifetime int64) error {
	sealedAccess, err := h.vault.seal(provider, access)
	if err != nil {
		return err
	}
	var sealedRefresh []byte
	if refresh != "" {
		if sealedRefresh, err = h.vault.seal(provider, refresh); err != nil {
			return err
		}
	}
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Sales of two Mercado Libre sellers must never be mixed: changing the
	// account requires disconnecting the previous one first.
	tag, err := tx.Exec(ctx, `INSERT INTO integration_connections(provider,status,external_id,account_name,encrypted_access,encrypted_refresh,expires_at,connected_by)
	 VALUES($1,'connected',$2,$3,$4,$5,NOW()+make_interval(secs=>$6),$7)
	 ON CONFLICT(provider) DO UPDATE SET status='connected',external_id=EXCLUDED.external_id,account_name=EXCLUDED.account_name,encrypted_access=EXCLUDED.encrypted_access,
	 encrypted_refresh=EXCLUDED.encrypted_refresh,expires_at=EXCLUDED.expires_at,connected_by=EXCLUDED.connected_by,connected_at=NOW(),last_error='',updated_at=NOW()
	 WHERE integration_connections.external_id=EXCLUDED.external_id OR $1='meta'`, provider, account, name, sealedAccess, sealedRefresh, lifetime, actor)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrOtherAccount
	}
	if err := audit(ctx, tx, actor, "integration_connected", map[string]any{"provider": provider, "account": account, "name": name}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Disconnect forgets the credentials. Imported sales and reports remain.
func (h *Hub) Disconnect(ctx context.Context, provider, actor string) error {
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var account string
	err = tx.QueryRow(ctx, `DELETE FROM integration_connections WHERE provider=$1 RETURNING external_id`, provider).Scan(&account)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotConnected
	}
	if err != nil {
		return err
	}
	if err := audit(ctx, tx, actor, "integration_disconnected", map[string]any{"provider": provider, "account": account}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
