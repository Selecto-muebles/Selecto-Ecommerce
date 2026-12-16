package handlers

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"time"

	"Selecto-Ecommerce/internal/infrastructure/database"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/service/media"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

func ProductImageHandler(db *database.DB, libraries ...postgresrepo.MediaRepository) gin.HandlerFunc {
	library := firstLibrary(db, libraries)
	return func(c *gin.Context) {
		id, table, err := productMediaIdentity(c.Param("id"))
		if err != nil || id <= 0 {
			apperrors.BadRequest(c, "invalid image id")
			return
		}
		width, asWebP, ok := imageVariantQuery(c)
		if !ok {
			return
		}
		var mimeType string
		var content []byte
		var size int
		var created time.Time
		if err := db.Pool.QueryRow(c, fmt.Sprintf(`SELECT mime_type,CASE WHEN mime_type='video/mp4' OR $2::integer>0 OR ($3 AND asset_id IS NOT NULL) THEN NULL ELSE content END,size_bytes,created_at FROM %s WHERE id=$1`, table), id, width, library.Enabled()).Scan(&mimeType, &content, &size, &created); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				c.Header("Cache-Control", "no-store")
				apperrors.JSON(c, http.StatusNotFound, apperrors.CodeNotFound, "image not found", nil)
				return
			}
			apperrors.Internal(c)
			return
		}
		// Once moved to the bucket the file is read from there; the copy in
		// PostgreSQL, while it lasts, is only used without a bucket.
		if library.Enabled() {
			asset, err := library.AssetOfProductMedia(c, table, id)
			if err == nil && asset.Kind == "video" {
				c.Header("Cache-Control", immutableMediaCache)
				serveClip(c, "product.mp4", fmt.Sprintf(`"clip-%d-%d"`, id, size), asset.SizeBytes, created, media.NewReader(c, library.Objects, asset.ObjectName, asset.SizeBytes))
				return
			}
			if err == nil {
				serveAssetImage(c, library, asset, width, asWebP, immutableMediaCache, "SELECT content FROM product_images WHERE id=$1", id)
				return
			}
			if !errors.Is(err, media.ErrNotFound) {
				mediaError(c, err)
				return
			}
		}
		// Uploaded media is never rewritten: a new photo or clip gets a new ID.
		c.Header("Cache-Control", immutableMediaCache)
		if mimeType == "video/mp4" {
			serveProductVideo(c, db, id, size, created)
			return
		}
		if width > 0 {
			key := imageRenditionKey{pool: db.Pool, id: id, width: width, size: size, created: created.UnixNano(), webp: asWebP}
			variant, err := productRenditions.load(key, func() ([]byte, string, error) {
				var original []byte
				err := db.Pool.QueryRow(c, "SELECT content FROM product_images WHERE id=$1", id).Scan(&original)
				return original, mimeType, err
			})
			if err != nil {
				c.Header("Cache-Control", "no-store")
				if errors.Is(err, pgx.ErrNoRows) {
					apperrors.JSON(c, http.StatusNotFound, apperrors.CodeNotFound, "image not found", nil)
					return
				}
				apperrors.Internal(c)
				return
			}
			c.Header("Content-Type", variant.mime)
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("ETag", variant.etag)
			http.ServeContent(c.Writer, c.Request, "product-image", created, bytes.NewReader(variant.content))
			return
		}
		c.Data(http.StatusOK, mimeType, content)
	}
}

func firstLibrary(db *database.DB, libraries []postgresrepo.MediaRepository) postgresrepo.MediaRepository {
	if len(libraries) > 0 {
		return libraries[0]
	}
	return postgresrepo.MediaRepository{Pool: db.Pool}
}
