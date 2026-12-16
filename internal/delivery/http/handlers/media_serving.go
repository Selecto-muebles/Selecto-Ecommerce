package handlers

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/service/media"
	"Selecto-Ecommerce/internal/shared/apperrors"

	"github.com/gin-gonic/gin"
)

// maxVideoRange bounds one answer: the gateway and Cloud Run reject responses
// over 32 MB, and players simply ask for the next part.
const maxVideoRange = 8 << 20

var assetRenditions = imageRenditionCache{maxBytes: 16 << 20, maxEntries: 256}

// serveClip answers byte ranges. An open-ended range is shortened to a bounded
// part, as RFC 9110 allows.
func serveClip(c *gin.Context, name, etag string, size int64, modified time.Time, content io.ReadSeeker) {
	c.Header("Content-Type", "video/mp4")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("ETag", etag)
	if raw, ok := strings.CutPrefix(c.GetHeader("Range"), "bytes="); ok && !strings.Contains(raw, ",") {
		first, last, _ := strings.Cut(raw, "-")
		start, err := strconv.ParseInt(first, 10, 64)
		if err == nil && start >= 0 && start < size {
			end, err := strconv.ParseInt(last, 10, 64)
			if err != nil || end >= size {
				end = size - 1
			}
			if end-start >= maxVideoRange {
				c.Request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, start+maxVideoRange-1))
			}
		}
	}
	http.ServeContent(c.Writer, c.Request, name, modified, content)
}

// imageVariantQuery reads ?w= and ?f=, shared by every public photo.
func imageVariantQuery(c *gin.Context) (width int, asWebP, ok bool) {
	if raw := c.Query("w"); raw != "" {
		width, _ = strconv.Atoi(raw)
		if width != 240 && width != 640 && width != 1280 && width != 1920 {
			apperrors.BadRequest(c, "invalid image width")
			return 0, false, false
		}
	}
	switch c.Query("f") {
	case "":
	case "webp":
		if width == 0 {
			apperrors.BadRequest(c, "image format requires a width")
			return 0, false, false
		}
		asWebP = true
	default:
		apperrors.BadRequest(c, "invalid image format")
		return 0, false, false
	}
	return width, asWebP, true
}

// PublicMediaHandler serves a library file by its random key. Library files are
// material to be published; the key cannot be guessed or enumerated.
func PublicMediaHandler(library postgresrepo.MediaRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		width, asWebP, ok := imageVariantQuery(c)
		if !ok {
			return
		}
		asset, err := library.GetByKey(c, c.Param("key"))
		if err == nil && !library.Enabled() {
			err = media.ErrDisabled
		}
		if err != nil {
			mediaError(c, err)
			return
		}
		if asset.Kind == "video" {
			c.Header("Cache-Control", immutableMediaCache)
			serveClip(c, "video.mp4", fmt.Sprintf(`"media-%d"`, asset.ID), asset.SizeBytes, asset.CreatedAt, media.NewReader(c, library.Objects, asset.ObjectName, asset.SizeBytes))
			return
		}
		serveAssetImage(c, library, asset, width, asWebP, immutableMediaCache, "")
	}
}

// serveAssetImage answers one photo. backup is an optional query for the copy
// that PostgreSQL may still have.
func serveAssetImage(c *gin.Context, library postgresrepo.MediaRepository, asset media.Asset, width int, asWebP bool, cache, backup string, args ...any) {
	// Until the purge, PostgreSQL still holds a copy: a storage outage must not
	// leave the store without photos.
	read := func() ([]byte, error) {
		content, err := library.Bytes(c, asset)
		if err != nil && backup != "" {
			var stored []byte
			if library.Pool.QueryRow(c, backup, args...).Scan(&stored) == nil && len(stored) > 0 {
				return stored, nil
			}
		}
		return content, err
	}
	if width == 0 {
		content, err := read()
		if err != nil {
			mediaError(c, err)
			return
		}
		c.Header("Cache-Control", cache)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, asset.MIME, content)
		return
	}
	key := imageRenditionKey{pool: library.Pool, id: int(asset.ID), width: width, size: int(asset.SizeBytes), created: asset.CreatedAt.UnixNano(), webp: asWebP}
	variant, err := assetRenditions.load(key, func() ([]byte, string, error) {
		content, err := read()
		return content, asset.MIME, err
	})
	if err != nil {
		mediaError(c, err)
		return
	}
	c.Header("Cache-Control", cache)
	c.Header("Content-Type", variant.mime)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("ETag", variant.etag)
	http.ServeContent(c.Writer, c.Request, "media", asset.CreatedAt, bytes.NewReader(variant.content))
}

func mediaError(c *gin.Context, err error) {
	c.Header("Cache-Control", "no-store")
	switch {
	case errors.Is(err, media.ErrNotFound):
		apperrors.JSON(c, http.StatusNotFound, apperrors.CodeNotFound, "El archivo no existe", nil)
	case errors.Is(err, media.ErrInUse):
		apperrors.JSON(c, http.StatusConflict, apperrors.CodeConflict, "El archivo se está usando en la tienda. Reemplazalo o sacalo de ahí antes de borrarlo", nil)
	case errors.Is(err, media.ErrDisabled):
		apperrors.JSON(c, http.StatusServiceUnavailable, apperrors.CodeServiceUnavailable, "La biblioteca todavía no está activada", nil)
	case errors.Is(err, media.ErrInvalid):
		apperrors.BadRequest(c, "Revisá el archivo: fotos JPEG, PNG o WebP de hasta 15 MB y 16 megapíxeles; videos MP4 H.264 de hasta 3 minutos y 100 MB")
	default:
		apperrors.Internal(c)
	}
}
