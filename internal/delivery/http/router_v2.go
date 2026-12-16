package http

import (
	"context"
	"log/slog"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/delivery/http/handlers"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/infrastructure/objectstore"
	"Selecto-Ecommerce/internal/repository/postgres"

	"github.com/gin-gonic/gin"
)

// mediaLibrary connects the library to its bucket. Without one, or if its
// credentials fail, the store keeps serving what PostgreSQL still has.
func mediaLibrary(db *database.DB, cfg *config.Config, logger *slog.Logger) postgres.MediaRepository {
	library := postgres.MediaRepository{Pool: db.Pool}
	if cfg.MediaBucket == "" {
		return library
	}
	bucket, err := objectstore.New(context.Background(), cfg.MediaBucket, cfg.MediaStorageEndpoint)
	if err != nil {
		logger.Error("media_storage_unavailable", "error", err)
		return library
	}
	library.Objects = bucket
	return library
}

func registerAdminV2(admin *gin.RouterGroup, db *database.DB, cfg *config.Config, logger *slog.Logger, library postgres.MediaRepository) {
	admin.GET("/admin/media", handlers.AdminListMediaHandler(library))
	admin.POST("/admin/media", handlers.AdminStartMediaUploadHandler(library, cfg.AdminURL))
	admin.GET("/admin/media/:id", handlers.AdminGetMediaHandler(library))
	admin.PATCH("/admin/media/:id", handlers.AdminUpdateMediaHandler(db, library))
	admin.DELETE("/admin/media/:id", handlers.AdminDeleteMediaHandler(db, library))
	admin.POST("/admin/media/:id/complete", handlers.AdminCompleteMediaUploadHandler(db, library, logger))
	admin.POST("/admin/media/:id/replace", handlers.AdminReplaceMediaHandler(library))
}
