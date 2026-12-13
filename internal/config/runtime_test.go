package config

import (
	"testing"
	"time"
)

func TestCloudRunRequiresExplicitAppEnv(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"service without APP_ENV": {"K_SERVICE": "destry-ecommerce-staging", "APP_ENV": ""},
		"job without APP_ENV":     {"CLOUD_RUN_JOB": "destry-expire-orders-staging", "APP_ENV": ""},
		"service in development":  {"K_SERVICE": "destry-ecommerce-staging", "APP_ENV": "development"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("K_SERVICE", env["K_SERVICE"])
			t.Setenv("CLOUD_RUN_JOB", env["CLOUD_RUN_JOB"])
			t.Setenv("APP_ENV", env["APP_ENV"])
			cfg := LoadConfig()
			if err := cfg.validateRuntime(); err == nil {
				t.Fatal("Cloud Run without an explicit APP_ENV was accepted")
			}
			if err := cfg.ValidateDatabaseCommand(); err == nil {
				t.Fatal("database command on Cloud Run without APP_ENV was accepted")
			}
		})
	}
	t.Setenv("K_SERVICE", "destry-ecommerce-staging")
	t.Setenv("CLOUD_RUN_JOB", "")
	t.Setenv("APP_ENV", "staging")
	if err := LoadConfig().validateRuntime(); err != nil {
		t.Fatalf("explicit APP_ENV rejected: %v", err)
	}
	t.Setenv("K_SERVICE", "")
	t.Setenv("APP_ENV", "")
	if err := LoadConfig().validateRuntime(); err != nil {
		t.Fatalf("local development without APP_ENV rejected: %v", err)
	}
}

func TestAdminTokensLastAtMostEightHours(t *testing.T) {
	t.Setenv("JWT_TTL", "")
	t.Setenv("ADMIN_JWT_TTL", "")
	cfg := LoadConfig()
	if cfg.JWTTTL != 12*time.Hour || cfg.TokenTTL("admin") != 8*time.Hour || cfg.TokenTTL("user") != 12*time.Hour {
		t.Fatalf("default TTLs = %v / admin %v", cfg.JWTTTL, cfg.TokenTTL("admin"))
	}
	cfg = &Config{JWTTTL: 72 * time.Hour}
	if cfg.TokenTTL("admin") != 8*time.Hour {
		t.Fatalf("admin TTL with a long JWT_TTL = %v", cfg.TokenTTL("admin"))
	}
	cfg = &Config{JWTTTL: time.Hour, AdminJWTTTL: 4 * time.Hour}
	if cfg.TokenTTL("admin") != time.Hour {
		t.Fatalf("admin TTL must not exceed JWT_TTL: %v", cfg.TokenTTL("admin"))
	}
	production := productionAPIConfig()
	production.AdminJWTTTL = 9 * time.Hour
	if err := production.Validate(); err == nil {
		t.Fatal("ADMIN_JWT_TTL above 8h accepted")
	}
}

func TestProductionAPIOnCloudRunRequiresEdgeSecret(t *testing.T) {
	cfg := productionAPIConfig()
	cfg.CloudRun = true
	cfg.AppEnvConfigured = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("production API on Cloud Run started without RATE_LIMIT_EDGE_SECRET")
	}
	cfg.RateLimitEdgeSecret = "edge-secret-with-at-least-32-characters"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("production API with the edge secret rejected: %v", err)
	}
	local := productionAPIConfig()
	if err := local.Validate(); err != nil {
		t.Fatalf("production config outside Cloud Run rejected: %v", err)
	}
}
