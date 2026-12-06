package handlers

import (
	"log/slog"
	"net/http"
	"strings"

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/logging"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
)

type CreateProductInput struct {
	Name  string  `json:"name"`
	Price float64 `json:"price"`
	Stock int     `json:"stock"`
}

type ProductResponse struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	Price          float64                `json:"price"`
	Stock          int                    `json:"stock"`
	Description    string                 `json:"description"`
	Category       string                 `json:"category"`
	CategorySlug   string                 `json:"category_slug"`
	Images         []productImageResponse `json:"images"`
	Videos         []productImageResponse `json:"videos,omitempty"`
	Options        []productOption        `json:"options"`
	Specifications productSpecifications  `json:"specifications"`
	ReviewSummary  productReviewSummary   `json:"review_summary"`
	Family         *productFamily         `json:"family,omitempty"`
}

func GetProductsHandler(db *database.DB, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		products, err := fetchActiveProducts(c, db)
		if err != nil {
			apperrors.Internal(c)
			return
		}

		logger.Debug(logging.EventProductCatalogListed, "products_count", len(products))
		c.Header("Cache-Control", publicCatalogCache)
		c.JSON(http.StatusOK, products)
	}
}

func fetchActiveProducts(c *gin.Context, db *database.DB) ([]ProductResponse, error) {
	rows, err := db.Pool.Query(c, `SELECT p.id,p.name,p.price,p.stock,p.description,p.category,COALESCE(c.slug,''),p.specifications
		FROM products p LEFT JOIN categories c ON c.id=p.category_id WHERE p.active=TRUE AND p.archived_at IS NULL ORDER BY p.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	products := make([]ProductResponse, 0)
	productIDs := make([]int, 0)
	for rows.Next() {
		var id int
		var product ProductResponse
		var specificationsRaw []byte
		if err := rows.Scan(&id, &product.Name, &product.Price, &product.Stock, &product.Description, &product.Category, &product.CategorySlug, &specificationsRaw); err != nil {
			return nil, err
		}
		product.Specifications, err = decodeSpecifications(specificationsRaw)
		if err != nil {
			return nil, err
		}
		product.ID = utils.EncodeID(id)
		products = append(products, product)
		productIDs = append(productIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	imagesByProduct, err := productImagesByProduct(c, db, productIDs)
	if err != nil {
		return nil, err
	}
	videosByProduct, err := productVideosByProduct(c, db, productIDs)
	if err != nil {
		return nil, err
	}
	optionsByProduct, err := productOptionsByProduct(c, db, productIDs)
	if err != nil {
		return nil, err
	}
	reviewsByProduct, err := productReviewSummaries(c, db, productIDs)
	if err != nil {
		return nil, err
	}
	familiesByProduct, err := productFamiliesByProduct(c, db, productIDs)
	if err != nil {
		return nil, err
	}
	for index, id := range productIDs {
		if family, ok := familiesByProduct[id]; ok {
			products[index].Family = &family
		}
		products[index].Images = imagesByProduct[id]
		products[index].Videos = videosByProduct[id]
		if products[index].Images == nil {
			products[index].Images = []productImageResponse{}
		}
		products[index].Options = optionsByProduct[id]
		if products[index].Options == nil {
			products[index].Options = []productOption{}
		}
		products[index].ReviewSummary = reviewsByProduct[id]
	}
	return products, nil
}

func CreateProductHandler(db *database.DB, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input CreateProductInput

		if err := c.ShouldBindJSON(&input); err != nil {
			logger.Warn(logging.EventProductCreationRejected, "reason", "invalid_payload")
			apperrors.BadRequest(c, "invalid input")
			return
		}

		if strings.TrimSpace(input.Name) == "" || input.Price <= 0 || input.Stock < 0 {
			logger.Warn(logging.EventProductCreationRejected, "reason", "invalid_product_data")
			apperrors.BadRequest(c, "name, price and stock must be valid")
			return
		}

		var productID int
		err := db.Pool.QueryRow(
			c,
			"INSERT INTO products (name, price, stock) VALUES ($1, $2, $3) RETURNING id",
			input.Name,
			input.Price,
			input.Stock,
		).Scan(&productID)

		if err != nil {
			apperrors.Internal(c)
			return
		}

		logger.Info(logging.EventProductCreated, "product_id", productID, "public_id", utils.EncodeID(productID), "stock", input.Stock)

		c.JSON(http.StatusOK, gin.H{
			"message":    "product created",
			"product_id": utils.EncodeID(productID),
		})
	}
}
