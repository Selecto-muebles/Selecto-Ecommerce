package http

import (
	"context"
	"log/slog"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/delivery/http/handlers"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/infrastructure/objectstore"
	"Selecto-Ecommerce/internal/integrations"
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

func registerAdminV2(admin *gin.RouterGroup, db *database.DB, cfg *config.Config, logger *slog.Logger, library postgres.MediaRepository, hub *integrations.Hub) {
	admin.GET("/admin/media", handlers.AdminListMediaHandler(library))
	admin.POST("/admin/media", handlers.AdminStartMediaUploadHandler(library, cfg.AdminURL))
	admin.GET("/admin/media/:id", handlers.AdminGetMediaHandler(library))
	admin.PATCH("/admin/media/:id", handlers.AdminUpdateMediaHandler(db, library))
	admin.DELETE("/admin/media/:id", handlers.AdminDeleteMediaHandler(db, library))
	admin.POST("/admin/media/:id/complete", handlers.AdminCompleteMediaUploadHandler(db, library, logger))
	admin.POST("/admin/media/:id/replace", handlers.AdminReplaceMediaHandler(library))

	admin.GET("/admin/integrations", handlers.AdminIntegrationsHandler(hub))
	admin.POST("/admin/integrations/:provider/start", handlers.AdminStartIntegrationHandler(hub, logger))
	admin.POST("/admin/integrations/:provider/sync", handlers.AdminSyncIntegrationHandler(hub, logger))
	admin.POST("/admin/integrations/:provider/disconnect", handlers.AdminDisconnectIntegrationHandler(hub, logger))

	admin.GET("/admin/reports/channels", handlers.AdminChannelReportHandler(hub))
	admin.GET("/admin/mercadolibre/listings", handlers.AdminListingsHandler(hub))
	admin.PUT("/admin/mercadolibre/listings/:item_id", handlers.AdminLinkListingHandler(db))
	admin.PUT("/admin/products/:id/cost", handlers.AdminProductCostHandler(db))

	admin.GET("/admin/reports/marketing", handlers.AdminMarketingReportHandler(hub))
	admin.GET("/admin/meta/options", handlers.AdminMetaOptionsHandler(hub, logger))
	admin.PUT("/admin/meta/settings", handlers.AdminMetaSettingsHandler(hub, logger))
	admin.GET("/admin/meta/campaigns", handlers.AdminCampaignsHandler(hub, logger))
	admin.PATCH("/admin/meta/campaigns/:id", handlers.AdminChangeCampaignHandler(hub, logger))
	admin.POST("/admin/meta/ads", handlers.AdminCreateAdHandler(hub, library, logger))
}
