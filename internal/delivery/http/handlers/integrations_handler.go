package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/metaads"
	"Selecto-Ecommerce/internal/integrations"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/service/media"
	"Selecto-Ecommerce/internal/shared/apperrors"

	"github.com/gin-gonic/gin"
)

func integrationError(c *gin.Context, logger *slog.Logger, err error) {
	var meta metaads.APIError
	switch {
	case errors.Is(err, integrations.ErrNotConfigured):
		apperrors.JSON(c, http.StatusServiceUnavailable, apperrors.CodeServiceUnavailable, "Falta cargar la aplicación de esta integración", nil)
	case errors.Is(err, integrations.ErrNotConnected), errors.Is(err, metaads.ErrGrantLost):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, "La cuenta no está conectada o le falta configuración. Revisala en Integraciones", nil)
	case errors.Is(err, integrations.ErrBusy):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, "Ya hay una actualización en marcha", nil)
	case errors.Is(err, integrations.ErrBudgetLimit):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, "Supera el tope de presupuesto diario cargado en Integraciones", nil)
	case errors.Is(err, integrations.ErrOtherAdAccount):
		apperrors.BadRequest(c, "Eso pertenece a otra cuenta publicitaria")
	case errors.Is(err, integrations.ErrInvalidChange):
		apperrors.BadRequest(c, "Revisá los datos. Si el presupuesto cambió mientras tanto, actualizá la pantalla")
	case errors.As(err, &meta):
		logger.Warn("meta_request_rejected", "status", meta.Status, "code", meta.Code, "message", meta.Message)
		apperrors.JSON(c, http.StatusBadGateway, apperrors.CodeBadGateway, "Meta no aceptó el pedido: "+meta.Message, nil)
	default:
		logger.Error("integration_request_failed", "error", err)
		apperrors.JSON(c, http.StatusBadGateway, apperrors.CodeBadGateway, "No se pudo completar el pedido. Probá de nuevo en un rato", nil)
	}
}

func AdminIntegrationsHandler(hub *integrations.Hub) gin.HandlerFunc {
	return func(c *gin.Context) {
		items := []integrations.Connection{}
		for _, provider := range []string{integrations.MercadoLibre, integrations.Meta} {
			item, err := hub.Connection(c, provider)
			if err != nil {
				apperrors.Internal(c)
				return
			}
			items = append(items, item)
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	}
}

func AdminStartIntegrationHandler(hub *integrations.Hub, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		target, err := hub.Start(c, c.Param("provider"), adminActor(c))
		if err != nil {
			integrationError(c, logger, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"authorization_url": target})
	}
}

// IntegrationCallbackHandler receives the account owner back from the provider.
// The one-time state proves that an admin started it; the code is never shown.
func IntegrationCallbackHandler(hub *integrations.Hub, adminURL string, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("Referrer-Policy", "no-referrer")
		provider, result := c.Param("provider"), "ok"
		if provider != integrations.MercadoLibre && provider != integrations.Meta {
			c.Status(http.StatusNotFound)
			return
		}
		// Losing the request halfway would spend the code without saving it.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 28*time.Second)
		defer cancel()
		err := integrations.ErrInvalidState
		if c.Query("error") != "" {
			result = "cancelada"
		} else if err = hub.Complete(ctx, provider, c.Query("code"), c.Query("state")); errors.Is(err, integrations.ErrOtherAccount) {
			result = "otra-cuenta"
		} else if err != nil {
			result = "error"
			logger.Warn("integration_callback_failed", "provider", provider, "error", err)
		}
		c.Redirect(http.StatusSeeOther, adminURL+"/integraciones?"+url.Values{"proveedor": {provider}, "estado": {result}}.Encode())
	}
}

func AdminDisconnectIntegrationHandler(hub *integrations.Hub, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := hub.Disconnect(c, c.Param("provider"), adminActor(c)); err != nil {
			integrationError(c, logger, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// AdminSyncIntegrationHandler brings what fits in one request. The rest of a
// long import continues in the scheduled job.
func AdminSyncIntegrationHandler(hub *integrations.Hub, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
		defer cancel()
		var err error
		switch c.Param("provider") {
		case integrations.MercadoLibre:
			err = hub.SyncMercadoLibre(ctx)
		case integrations.Meta:
			err = hub.SyncMeta(ctx)
		default:
			err = integrations.ErrNotConfigured
		}
		if err != nil {
			integrationError(c, logger, err)
			return
		}
		connection, err := hub.Connection(c, c.Param("provider"))
		if err != nil {
			apperrors.Internal(c)
			return
		}
		c.JSON(http.StatusOK, connection)
	}
}

func AdminMetaOptionsHandler(hub *integrations.Hub, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		options, err := hub.MetaOptions(c, c.Query("ad_account_id"))
		if err != nil {
			integrationError(c, logger, err)
			return
		}
		c.JSON(http.StatusOK, options)
	}
}

func AdminMetaSettingsHandler(hub *integrations.Hub, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input integrations.MetaSettings
		if err := c.ShouldBindJSON(&input); err != nil {
			integrationError(c, logger, integrations.ErrInvalidChange)
			return
		}
		saved, err := hub.SaveMetaSettings(c, input, adminActor(c))
		if err != nil {
			integrationError(c, logger, err)
			return
		}
		c.JSON(http.StatusOK, saved)
	}
}

func AdminCampaignsHandler(hub *integrations.Hub, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		live, err := hub.LiveCampaigns(c)
		if err != nil {
			integrationError(c, logger, err)
			return
		}
		c.JSON(http.StatusOK, live)
	}
}

func AdminChangeCampaignHandler(hub *integrations.Hub, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input integrations.Change
		if err := c.ShouldBindJSON(&input); err != nil {
			integrationError(c, logger, integrations.ErrInvalidChange)
			return
		}
		input.ID = c.Param("id")
		if err := hub.ChangeCampaign(c, input, adminActor(c)); err != nil {
			integrationError(c, logger, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"changed": true})
	}
}

func AdminCreateAdHandler(hub *integrations.Hub, library postgresrepo.MediaRepository, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			integrations.NewAd
			AssetID string `json:"asset_id"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			integrationError(c, logger, integrations.ErrInvalidChange)
			return
		}
		asset, err := assetByPublicID(c, library, strings.TrimSpace(input.AssetID))
		if err == nil && !library.Enabled() {
			err = media.ErrDisabled
		}
		if err != nil {
			mediaError(c, err)
			return
		}
		input.NewAd.Asset = asset
		campaign, err := hub.CreateAd(c, input.NewAd, adminActor(c))
		if err != nil {
			integrationError(c, logger, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"campaign_id": campaign})
	}
}
