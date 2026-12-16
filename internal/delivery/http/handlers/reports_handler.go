package handlers

import (
	"encoding/json"
	"net/http"
	"regexp"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/integrations"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
)

var listingID = regexp.MustCompile(`^ML[A-Z][0-9]{4,20}$`)
var variationID = regexp.MustCompile(`^[0-9]{0,20}$`)

// reportRange reads ?from=&to= as whole Argentine days, both included.
func reportRange(c *gin.Context) (postgresrepo.Range, bool) {
	location := time.FixedZone("ART", -3*60*60)
	from, errFrom := time.ParseInLocation(time.DateOnly, c.Query("from"), location)
	to, errTo := time.ParseInLocation(time.DateOnly, c.Query("to"), location)
	to = to.AddDate(0, 0, 1)
	if errFrom != nil || errTo != nil || !from.Before(to) || to.Sub(from) > 367*24*time.Hour {
		apperrors.BadRequest(c, "Elegí un período de hasta un año")
		return postgresrepo.Range{}, false
	}
	return postgresrepo.Range{From: from, To: to}, true
}

func AdminChannelReportHandler(hub *integrations.Hub) gin.HandlerFunc {
	store := postgresrepo.ReportStore{Pool: hub.Pool}
	return func(c *gin.Context) {
		period, ok := reportRange(c)
		if !ok {
			return
		}
		connection, err := hub.Connection(c, integrations.MercadoLibre)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		report, err := store.Channels(c, period, connection.AccountID)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		c.JSON(http.StatusOK, gin.H{"report": report, "mercadolibre": connection})
	}
}

func AdminMarketingReportHandler(hub *integrations.Hub) gin.HandlerFunc {
	store := postgresrepo.ReportStore{Pool: hub.Pool}
	return func(c *gin.Context) {
		period, ok := reportRange(c)
		if !ok {
			return
		}
		connection, err := hub.Connection(c, integrations.Meta)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		var settings integrations.MetaSettings
		if len(connection.Settings) > 0 {
			_ = json.Unmarshal(connection.Settings, &settings)
		}
		report, err := store.Marketing(c, period, settings.AdAccountID)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		c.JSON(http.StatusOK, gin.H{"report": report, "meta": connection})
	}
}

func AdminListingsHandler(hub *integrations.Hub) gin.HandlerFunc {
	store := postgresrepo.ReportStore{Pool: hub.Pool}
	return func(c *gin.Context) {
		connection, err := hub.Connection(c, integrations.MercadoLibre)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		items, err := store.Listings(c, connection.AccountID)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	}
}

func AdminLinkListingHandler(db *database.DB) gin.HandlerFunc {
	store := postgresrepo.ReportStore{Pool: db.Pool}
	return func(c *gin.Context) {
		var input struct {
			VariationID string `json:"variation_id"`
			ProductID   string `json:"product_id"`
		}
		item, product := c.Param("item_id"), 0
		err := c.ShouldBindJSON(&input)
		if err == nil && input.ProductID != "" {
			product, err = utils.DecodeID(input.ProductID)
		}
		if err != nil || !listingID.MatchString(item) || !variationID.MatchString(input.VariationID) {
			apperrors.BadRequest(c, "Revisá la publicación y el producto")
			return
		}
		if err := store.LinkListing(c, item, input.VariationID, product, adminActor(c)); err != nil {
			apperrors.Internal(c)
			return
		}
		_ = writeAudit(c, db, adminActor(c), "mercadolibre_listing_linked", "product", product, gin.H{"item_id": item, "variation_id": input.VariationID})
		c.Status(http.StatusNoContent)
	}
}

func AdminProductCostHandler(db *database.DB) gin.HandlerFunc {
	store := postgresrepo.ReportStore{Pool: db.Pool}
	return func(c *gin.Context) {
		product, ok := adminIDParam(c, "id")
		if !ok {
			return
		}
		var input struct {
			CostCents *int64 `json:"cost_cents"`
		}
		if err := c.ShouldBindJSON(&input); err != nil || input.CostCents == nil || *input.CostCents < 0 || *input.CostCents > 100_000_000_00 {
			apperrors.BadRequest(c, "Revisá el costo")
			return
		}
		found, err := store.SetCost(c, product, *input.CostCents, adminActor(c))
		if err != nil {
			apperrors.Internal(c)
			return
		}
		if !found {
			apperrors.JSON(c, http.StatusNotFound, apperrors.CodeNotFound, "product not found", nil)
			return
		}
		_ = writeAudit(c, db, adminActor(c), "product_cost_updated", "product", product, gin.H{"cost_cents": *input.CostCents})
		c.Status(http.StatusNoContent)
	}
}
