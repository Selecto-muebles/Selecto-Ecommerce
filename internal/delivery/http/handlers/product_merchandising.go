package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"Selecto-Ecommerce/internal/infrastructure/database"
	catalogservice "Selecto-Ecommerce/internal/service/catalog"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

type productImageResponse struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	AltText   string `json:"alt_text"`
	SortOrder int    `json:"sort_order"`
}

type productOption = catalogservice.Option

func productImages(ctx context.Context, db *database.DB, productID int) ([]productImageResponse, error) {
	rows, err := db.Pool.Query(ctx, `SELECT id, alt_text, sort_order FROM product_images WHERE product_id=$1 ORDER BY sort_order, id`, productID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]productImageResponse, 0)
	for rows.Next() {
		var id int
		var item productImageResponse
		if err := rows.Scan(&id, &item.AltText, &item.SortOrder); err != nil {
			return nil, err
		}
		item.ID = utils.EncodeID(id)
		item.URL = "/product-images/" + item.ID
		items = append(items, item)
	}
	return items, rows.Err()
}

func productImagesByProduct(ctx context.Context, db *database.DB, productIDs []int) (map[int][]productImageResponse, error) {
	result := make(map[int][]productImageResponse, len(productIDs))
	rows, err := db.Pool.Query(ctx, `SELECT product_id,id,alt_text,sort_order FROM product_images WHERE product_id=ANY($1) ORDER BY product_id,sort_order,id`, productIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var productID, id int
		var item productImageResponse
		if err := rows.Scan(&productID, &id, &item.AltText, &item.SortOrder); err != nil {
			return nil, err
		}
		item.ID = utils.EncodeID(id)
		item.URL = "/product-images/" + item.ID
		result[productID] = append(result[productID], item)
	}
	return result, rows.Err()
}

func productOptions(ctx context.Context, db *database.DB, productID int) ([]productOption, error) {
	rows, err := db.Pool.Query(ctx, `SELECT name, values, sort_order FROM product_options WHERE product_id=$1 ORDER BY sort_order, id`, productID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]productOption, 0)
	for rows.Next() {
		var item productOption
		var raw []byte
		if err := rows.Scan(&item.Name, &raw, &item.SortOrder); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &item.Values); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func productOptionsByProduct(ctx context.Context, db *database.DB, productIDs []int) (map[int][]productOption, error) {
	result := make(map[int][]productOption, len(productIDs))
	rows, err := db.Pool.Query(ctx, `SELECT product_id,name,values,sort_order FROM product_options WHERE product_id=ANY($1) ORDER BY product_id,sort_order,id`, productIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var productID int
		var item productOption
		var raw []byte
		if err := rows.Scan(&productID, &item.Name, &raw, &item.SortOrder); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &item.Values); err != nil {
			return nil, err
		}
		result[productID] = append(result[productID], item)
	}
	return result, rows.Err()
}

func replaceProductOptions(ctx context.Context, tx pgx.Tx, productID int, options []productOption) error {
	if _, err := tx.Exec(ctx, `DELETE FROM product_options WHERE product_id=$1`, productID); err != nil {
		return err
	}
	for _, option := range options {
		values, err := json.Marshal(option.Values)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO product_options (product_id, name, values, sort_order) VALUES ($1,$2,$3,$4)`, productID, option.Name, values, option.SortOrder); err != nil {
			return err
		}
	}
	return nil
}

func AdminUpdateProductImageHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		productID, ok := adminIDParam(c, "id")
		if !ok {
			return
		}
		imageID, table, err := productMediaIdentity(c.Param("image_id"))
		if err != nil || imageID <= 0 {
			apperrors.BadRequest(c, "invalid image id")
			return
		}
		var input struct {
			AltText   *string `json:"alt_text"`
			SortOrder *int    `json:"sort_order"`
		}
		if err := c.ShouldBindJSON(&input); err != nil || (input.AltText == nil && input.SortOrder == nil) {
			apperrors.BadRequest(c, "at least one field is required")
			return
		}
		if input.SortOrder != nil && *input.SortOrder < 0 {
			apperrors.BadRequest(c, "sort_order must be non-negative")
			return
		}
		alt := ""
		order := 0
		if err := db.Pool.QueryRow(c, fmt.Sprintf(`SELECT alt_text,sort_order FROM %s WHERE id=$1 AND product_id=$2`, table), imageID, productID).Scan(&alt, &order); err != nil {
			handleAdminLookupErr(c, err, "image not found")
			return
		}
		if input.AltText != nil {
			alt = strings.TrimSpace(*input.AltText)
			if len(alt) > 180 {
				apperrors.BadRequest(c, "alt_text is too long")
				return
			}
		}
		if input.SortOrder != nil {
			order = *input.SortOrder
		}
		if _, err := db.Pool.Exec(c, fmt.Sprintf(`UPDATE %s SET alt_text=$1,sort_order=$2 WHERE id=$3 AND product_id=$4`, table), alt, order, imageID, productID); err != nil {
			apperrors.Internal(c)
			return
		}
		images, _ := productImages(c, db, productID)
		c.JSON(http.StatusOK, images)
	}
}

func AdminDeleteProductImageHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		productID, ok := adminIDParam(c, "id")
		if !ok {
			return
		}
		imageID, table, err := productMediaIdentity(c.Param("image_id"))
		if err != nil || imageID <= 0 {
			apperrors.BadRequest(c, "invalid image id")
			return
		}
		command, err := db.Pool.Exec(c, fmt.Sprintf(`DELETE FROM %s WHERE id=$1 AND product_id=$2`, table), imageID, productID)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		if command.RowsAffected() == 0 {
			apperrors.JSON(c, http.StatusNotFound, apperrors.CodeNotFound, "image not found", nil)
			return
		}
		_ = writeAudit(c, db, adminActor(c), "product_image_deleted", "product", productID, gin.H{"image_id": c.Param("image_id")})
		c.Status(http.StatusNoContent)
	}
}
