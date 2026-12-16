package http

import (
	"context"
	"log/slog"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/jobs"
	"Selecto-Ecommerce/internal/shared/logging"
)

func StartExpiredOrderWorker(ctx context.Context, db *database.DB, cfg *config.Config, logger *slog.Logger) {
	go func() {
		process := func() {
			if err := jobs.Run(ctx, jobs.ExpireOrders, db, cfg, logger); err != nil {
				logger.Error(logging.EventExpiredOrderReleaseFailed, "error", err)
			}
		}
		process()
		ticker := time.NewTicker(cfg.ReleaseWorkerInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				process()
			}
		}
	}()
}
