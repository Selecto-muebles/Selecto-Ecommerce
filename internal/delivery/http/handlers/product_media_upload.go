package handlers

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/database"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	catalogservice "Selecto-Ecommerce/internal/service/catalog"
	"Selecto-Ecommerce/internal/service/media"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const maxProductImageBytes = 5 << 20

// AdminUploadProductImageHandler adds a photo or a clip to a product: a new file
// (multipart) or one already in the library (JSON with asset_id).
func AdminUploadProductImageHandler(db *database.DB, libraries ...postgresrepo.MediaRepository) gin.HandlerFunc {
	library := firstLibrary(db, libraries)
	return func(c *gin.Context) {
		productID, ok := adminIDParam(c, "id")
		if !ok {
			return
		}
		var exists bool
		if err := db.Pool.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM products WHERE id=$1)`, productID).Scan(&exists); err != nil || !exists {
			handleAdminLookupErr(c, pgx.ErrNoRows, "product not found")
			return
		}
		var asset media.Asset
		var content []byte
		if c.ContentType() == "application/json" {
			asset, ok = libraryAssetForProduct(c, library)
		} else {
			asset, content, ok = uploadedProductMedia(c, library)
		}
		if !ok {
			return
		}
		table := "product_images"
		if asset.Kind == "video" {
			table = "product_videos"
		}
		var id int
		if err := db.Pool.QueryRow(c, fmt.Sprintf(`INSERT INTO %s (product_id,mime_type,alt_text,sort_order,content,size_bytes,asset_id) VALUES ($1,$2,$3,GREATEST(COALESCE((SELECT MAX(sort_order) FROM product_images WHERE product_id=$1),-1),COALESCE((SELECT MAX(sort_order) FROM product_videos WHERE product_id=$1),-1))+1,$4,$5,NULLIF($6::BIGINT,0)) RETURNING id`, table),
			productID, asset.MIME, asset.AltText, content, asset.SizeBytes, asset.ID).Scan(&id); err != nil {
			apperrors.Internal(c)
			return
		}
		mediaID := utils.EncodeID(id)
		if asset.Kind == "video" {
			mediaID = "video-" + mediaID
		}
		_ = writeAudit(c, db, adminActor(c), "product_image_uploaded", "product", productID, gin.H{"image_id": mediaID, "size_bytes": asset.SizeBytes, "mime_type": asset.MIME, "asset_id": asset.ID})
		images, _ := productImages(c, db, productID)
		c.JSON(http.StatusCreated, images)
	}
}

func libraryAssetForProduct(c *gin.Context, library postgresrepo.MediaRepository) (media.Asset, bool) {
	var input struct {
		AssetID string `json:"asset_id"`
		AltText string `json:"alt_text"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		mediaError(c, media.ErrInvalid)
		return media.Asset{}, false
	}
	asset, err := assetByPublicID(c, library, input.AssetID)
	if err == nil && (!library.Enabled() || asset.Status != "ready") {
		err = media.ErrNotFound
	}
	if err != nil {
		mediaError(c, err)
		return asset, false
	}
	if alt := strings.TrimSpace(input.AltText); alt != "" {
		asset.AltText = alt
	} else if asset.AltText == "" {
		asset.AltText = asset.Filename
	}
	if len(asset.AltText) > 180 {
		apperrors.BadRequest(c, "alt_text is too long")
		return asset, false
	}
	return asset, true
}

// uploadedProductMedia validates a direct upload. With a library the file goes
// to the bucket and only its reference is stored; without one, its bytes are.
func uploadedProductMedia(c *gin.Context, library postgresrepo.MediaRepository) (media.Asset, []byte, bool) {
	// Relax only an authenticated media upload, not ordinary API requests.
	_ = http.NewResponseController(c.Writer).SetReadDeadline(time.Now().Add(90 * time.Second))
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(100 * time.Second))
	fail := func(message string) (media.Asset, []byte, bool) {
		apperrors.BadRequest(c, message)
		return media.Asset{}, nil, false
	}
	if err := c.Request.ParseMultipartForm(maxProductImageBytes); err != nil {
		return fail("invalid image upload")
	}
	defer c.Request.MultipartForm.RemoveAll()
	file, header, err := c.Request.FormFile("image")
	if err != nil {
		return fail("image is required")
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, catalogservice.MaxVideoBytes+1))
	if err != nil || len(content) == 0 || len(content) > catalogservice.MaxVideoBytes {
		return fail("El archivo está vacío o supera los 20 MB")
	}
	mimeType := http.DetectContentType(content)
	if mimeType == "video/mp4" {
		if err := catalogservice.ValidateProductVideo(content); err != nil {
			return fail(err.Error())
		}
	} else if (mimeType != "image/jpeg" && mimeType != "image/png" && mimeType != "image/webp") || len(content) > maxProductImageBytes {
		return fail("Las fotos deben ser JPEG, PNG o WebP de hasta 5 MB. Los videos, MP4 H.264 de hasta 60 segundos y 20 MB")
	}
	altText := strings.TrimSpace(c.PostForm("alt_text"))
	if altText == "" {
		altText = strings.TrimSpace(header.Filename)
	}
	if len(altText) > 180 {
		return fail("alt_text is too long")
	}
	if !library.Enabled() {
		kind := "image"
		if mimeType == "video/mp4" {
			kind = "video"
		}
		return media.Asset{Kind: kind, MIME: mimeType, AltText: altText, SizeBytes: int64(len(content))}, content, true
	}
	asset, err := storeInLibrary(c, library, content, header.Filename, mimeType, "Productos", altText)
	if err != nil {
		mediaError(c, err)
		return asset, nil, false
	}
	asset.AltText = altText
	return asset, nil, true
}
