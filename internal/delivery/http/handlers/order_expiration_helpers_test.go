package handlers

import (
	"context"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/database"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	orderservice "Selecto-Ecommerce/internal/service/orders"
)

// ReleaseExpiredPendingOrdersWithAudit runs the same expiration as the scheduled
// job (jobs.ExpireOrders) for integration tests.
func ReleaseExpiredPendingOrdersWithAudit(ctx context.Context, db *database.DB, olderThan time.Duration, batchSize int) (int64, error) {
	return orderservice.NewExpirer(postgresrepo.NewOrderRepository(db, nil)).Release(ctx, olderThan, batchSize, true)
}
