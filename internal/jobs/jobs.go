package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	mailinfra "Selecto-Ecommerce/internal/infrastructure/email"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/service/logistics"
	orderservice "Selecto-Ecommerce/internal/service/orders"
	"Selecto-Ecommerce/internal/shared/logging"
)

const (
	ExpireOrders    = "expire-orders"
	EmailOutbox     = "email-outbox"
	LogisticsCutoff = "logistics-cutoff"
)

// Names lists every job the binary accepts.
var Names = []string{ExpireOrders, EmailOutbox, LogisticsCutoff, MediaMigrate, MediaPurge, IntegrationsSync}

func Run(ctx context.Context, name string, db *database.DB, cfg *config.Config, logger *slog.Logger) error {
	switch name {
	case ExpireOrders:
		_, err := runExpiredOrders(ctx, db, cfg, logger)
		return err
	case EmailOutbox:
		_, err := runEmailOutbox(ctx, db, cfg, logger)
		return err
	case LogisticsCutoff:
		batches, err := (logistics.Store{Pool: db.Pool}).PrepareDue(ctx, time.Now())
		if err == nil {
			logger.Info("logistics_cutoff_completed", "batches_created", len(batches))
		}
		return err
	case MediaMigrate, MediaPurge:
		return runMedia(ctx, name, db, cfg, logger)
	case IntegrationsSync:
		return runIntegrations(ctx, db, cfg, logger)
	default:
		return configError(name)
	}
}

func runExpiredOrders(ctx context.Context, db *database.DB, cfg *config.Config, logger *slog.Logger) (int64, error) {
	expirer := orderservice.NewExpirer(postgresrepo.NewOrderRepository(db, nil))
	var total int64
	for batch := 0; batch < cfg.ReleaseWorkerMaxBatches; batch++ {
		released, err := expirer.Release(ctx, cfg.OrderPendingTTL, cfg.ReleaseWorkerBatchSize, true)
		if err != nil {
			return total, err
		}
		total += released
		if released < int64(cfg.ReleaseWorkerBatchSize) {
			break
		}
	}
	logger.Info(logging.EventExpiredOrderReleaseCompleted, "orders_released", total)
	if _, err := db.Pool.Exec(ctx, "DELETE FROM customer_refresh_sessions WHERE expires_at <= NOW()"); err != nil {
		return total, err
	}
	return total, nil
}

func runEmailOutbox(ctx context.Context, db *database.DB, cfg *config.Config, logger *slog.Logger) (int, error) {
	worker := mailinfra.NewWorker(db, mailinfra.NewSMTPMailer(mailinfra.SMTPConfig{
		Host: cfg.SMTPHost, Port: cfg.SMTPPort, Username: cfg.SMTPUsername,
		Password: cfg.SMTPPassword, From: cfg.SMTPFrom, TLSMode: cfg.SMTPTLSMode,
	}), logger, 0, cfg.EmailWorkerBatchSize)
	emailProcessed, emailErr := worker.ProcessBatch(ctx)
	marketingProcessed, marketingErr := runMarketingSync(ctx, db, cfg, logger)
	logger.Info("email_outbox_job_completed", "emails_processed", emailProcessed, "marketing_processed", marketingProcessed, "failed", emailErr != nil || marketingErr != nil)
	return emailProcessed + marketingProcessed, errors.Join(emailErr, marketingErr)
}

type unknownJobError string

func (err unknownJobError) Error() string { return "unknown job: " + string(err) }

func configError(name string) error { return unknownJobError(name) }
