package config

import (
	"encoding/base64"
	"errors"
	"strings"
)

// IntegrationsConfig holds the two external applications. Each one stays off
// until its three values exist; nothing else in the store depends on them.
type IntegrationsConfig struct {
	EncryptionKey     string
	MercadoLibre      OAuthApp
	Meta              OAuthApp
	MercadoLibreAPI   string
	MercadoLibreLogin string
	MetaGraph         string
	MetaLogin         string
}

type OAuthApp struct{ ClientID, ClientSecret, RedirectURL string }

func (app OAuthApp) Configured() bool {
	return app.ClientID != "" && app.ClientSecret != "" && app.RedirectURL != ""
}

func loadIntegrations() IntegrationsConfig {
	value := func(key string) string { return strings.TrimSpace(getEnv(key, "")) }
	endpoint := func(key, fallback string) string { return strings.TrimRight(getNonEmptyEnv(key, fallback), "/") }
	return IntegrationsConfig{
		EncryptionKey:     value("INTEGRATIONS_ENCRYPTION_KEY"),
		MercadoLibre:      OAuthApp{value("MERCADOLIBRE_CLIENT_ID"), value("MERCADOLIBRE_CLIENT_SECRET"), value("MERCADOLIBRE_REDIRECT_URL")},
		Meta:              OAuthApp{value("META_APP_ID"), value("META_APP_SECRET"), value("META_REDIRECT_URL")},
		MercadoLibreAPI:   endpoint("MERCADOLIBRE_API_URL", "https://api.mercadolibre.com"),
		MercadoLibreLogin: endpoint("MERCADOLIBRE_LOGIN_URL", "https://auth.mercadolibre.com.ar/authorization"),
		MetaGraph:         endpoint("META_GRAPH_URL", "https://graph.facebook.com/v27.0"),
		MetaLogin:         endpoint("META_LOGIN_URL", "https://www.facebook.com/v27.0/dialog/oauth"),
	}
}

func (c *Config) validateIntegrations() error {
	if !c.Integrations.MercadoLibre.Configured() && !c.Integrations.Meta.Configured() {
		return nil
	}
	key, err := base64.StdEncoding.DecodeString(c.Integrations.EncryptionKey)
	if err != nil || len(key) != 32 {
		return errors.New("INTEGRATIONS_ENCRYPTION_KEY must be a base64-encoded 32-byte key")
	}
	if c.AppEnv != "production" {
		return nil
	}
	for _, address := range []string{c.Integrations.MercadoLibre.RedirectURL, c.Integrations.Meta.RedirectURL, c.Integrations.MercadoLibreAPI, c.Integrations.MetaGraph} {
		if address != "" && !strings.HasPrefix(address, "https://") {
			return errors.New("integration addresses must use HTTPS in production")
		}
	}
	return nil
}
