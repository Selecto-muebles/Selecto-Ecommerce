package config

import (
	"errors"
	"net/mail"
	"time"
)

func (c *Config) ValidateJob(name string) error {
	if err := c.validateRuntime(); err != nil {
		return err
	}
	if err := c.validateDatabase(); err != nil {
		return err
	}
	if c.JobTimeout <= 0 || c.JobTimeout > time.Hour {
		return errors.New("JOB_TIMEOUT must be positive and at most 1h")
	}
	switch name {
	case "expire-orders":
		if c.OrderPendingTTL <= 0 || c.ReleaseWorkerBatchSize <= 0 || c.ReleaseWorkerBatchSize > 1000 {
			return errors.New("expired order job settings are invalid")
		}
		if c.ReleaseWorkerMaxBatches <= 0 || c.ReleaseWorkerMaxBatches > 100 {
			return errors.New("RELEASE_WORKER_MAX_BATCHES must be between 1 and 100")
		}
	case "email-outbox":
		if c.EmailWorkerBatchSize <= 0 || c.EmailWorkerBatchSize > 100 {
			return errors.New("EMAIL_WORKER_BATCH_SIZE must be between 1 and 100")
		}
		if err := c.validateSMTP(); err != nil {
			return err
		}
		if err := c.validateBrevo(); err != nil {
			return err
		}
	case "logistics-cutoff":
		// The scheduled job needs only the existing database connection.
	case "integrations-sync":
		return c.validateIntegrations()
	case "media-migrate", "media-purge":
		if c.MediaBucket == "" {
			return errors.New("MEDIA_BUCKET is required")
		}
	default:
		return errors.New("unknown job")
	}
	return nil
}

func (c *Config) ValidateDatabaseCommand() error {
	if err := c.validateRuntime(); err != nil {
		return err
	}
	if err := c.validateDatabase(); err != nil {
		return err
	}
	if c.JobTimeout <= 0 || c.JobTimeout > time.Hour {
		return errors.New("JOB_TIMEOUT must be positive and at most 1h")
	}
	return nil
}

func (c *Config) validateDatabase() error {
	if c.DatabaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	if c.DatabaseSchema != "public" && c.DatabaseSchema != "commerce" {
		return errors.New("DB_SCHEMA must be public or commerce")
	}
	if c.DatabaseMaxConns <= 0 || c.DatabaseMaxConns > 200 {
		return errors.New("DB_MAX_CONNS must be between 1 and 200")
	}
	if c.DatabaseMinConns < 0 || c.DatabaseMinConns > c.DatabaseMaxConns {
		return errors.New("DB_MIN_CONNS must be between 0 and DB_MAX_CONNS")
	}
	if c.DatabaseMaxConnLifetime <= 0 || c.DatabaseMaxConnIdleTime <= 0 {
		return errors.New("database connection lifetimes must be positive")
	}
	return nil
}

func (c *Config) validateSMTP() error {
	if c.SMTPHost == "" || c.SMTPUsername == "" || c.SMTPPassword == "" || c.SMTPFrom == "" {
		return errors.New("SMTP_HOST, SMTP_USERNAME, SMTP_PASSWORD and SMTP_FROM are required")
	}
	if c.SMTPPort <= 0 {
		return errors.New("SMTP_PORT must be configured")
	}
	if _, err := mail.ParseAddress(c.SMTPFrom); err != nil {
		return errors.New("SMTP_FROM must be a valid email address")
	}
	if c.SMTPTLSMode == "none" {
		return errors.New("SMTP_TLS_MODE cannot be none")
	}
	return nil
}
