package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/infrastructure/objectstore"
	"Selecto-Ecommerce/internal/integrations"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
)

// IntegrationsSync keeps the external accounts and their figures up to date.
const IntegrationsSync = "integrations-sync"

func runIntegrations(ctx context.Context, db *database.DB, cfg *config.Config, logger *slog.Logger) error {
	library := postgresrepo.MediaRepository{Pool: db.Pool}
	if cfg.MediaBucket != "" {
		bucket, err := objectstore.New(ctx, cfg.MediaBucket, cfg.MediaStorageEndpoint)
		if err != nil {
			return err
		}
		library.Objects = bucket
	}
	hub := integrations.New(db.Pool, cfg, library, logger)
	var failures error
	// Each step has its own time: a slow provider does not stop the others.
	for _, step := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"meta_purchases", hub.ReportPurchases}, {"mercadolibre", hub.SyncMercadoLibre}, {"meta_insights", hub.SyncMeta},
		{"visitor_data", hub.ForgetVisitors}, {"abandoned_uploads", func(ctx context.Context) error { return removeAbandonedUploads(ctx, library) }},
	} {
		stepCtx, cancel := context.WithTimeout(ctx, cfg.JobTimeout/4)
		err := step.run(stepCtx)
		cancel()
		if errors.Is(err, integrations.ErrNotConfigured) || errors.Is(err, integrations.ErrNotConnected) || errors.Is(err, integrations.ErrBusy) {
			continue
		}
		if err != nil {
			failures = errors.Join(failures, err)
			logger.Error("integration_step_failed", "step", step.name, "error", err)
			continue
		}
		logger.Info("integration_step_completed", "step", step.name)
	}
	return failures
}

func removeAbandonedUploads(ctx context.Context, library postgresrepo.MediaRepository) error {
	if !library.Enabled() {
		return nil
	}
	items, err := library.AbandonedUploads(ctx, 50)
	if err != nil {
		return err
	}
	for _, item := range items {
		if time.Since(item.CreatedAt) < 7*24*time.Hour {
			continue
		}
		if err := library.Delete(ctx, item); err != nil {
			return err
		}
	}
	return nil
}
