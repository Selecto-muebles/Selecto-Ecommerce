package handlers

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"Selecto-Ecommerce/internal/infrastructure/database"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/service/media"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

func assetResponse(asset media.Asset) gin.H {
	return gin.H{
		"id": utils.EncodeID(int(asset.ID)), "url": "/media/" + asset.PublicKey, "kind": asset.Kind, "mime_type": asset.MIME, "status": asset.Status,
		"filename": asset.Filename, "folder": asset.Folder, "alt_text": asset.AltText, "tags": asset.Tags, "size_bytes": asset.SizeBytes,
		"width": asset.Width, "height": asset.Height, "duration_ms": asset.DurationMS, "usage_count": asset.UsageCount,
		"created_by": asset.CreatedBy, "created_at": asset.CreatedAt,
	}
}

func AdminListMediaHandler(library postgresrepo.MediaRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		page := adminPagination(c)
		folder, folderSet := c.GetQuery("folder")
		items, total, err := library.List(c, media.Filter{
			Search: strings.TrimSpace(c.Query("q")), Folder: folder, FolderSet: folderSet, Tag: strings.ToLower(strings.TrimSpace(c.Query("tag"))),
			Kind: c.Query("kind"), Limit: page.PageSize, Offset: page.Offset,
		})
		if err != nil {
			apperrors.Internal(c)
			return
		}
		folders, err := library.Folders(c)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		out := make([]gin.H, 0, len(items))
		for _, item := range items {
			out = append(out, assetResponse(item))
		}
		c.JSON(http.StatusOK, gin.H{"items": out, "total": total, "page": page.Page, "page_size": page.PageSize, "folders": folders, "enabled": library.Enabled()})
	}
}

// AdminStartMediaUploadHandler registers the file and returns the address the
// browser uploads it to, straight to the bucket.
func AdminStartMediaUploadHandler(library postgresrepo.MediaRepository, adminOrigin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !library.Enabled() {
			mediaError(c, media.ErrDisabled)
			return
		}
		var input struct {
			Filename  string   `json:"filename"`
			MIME      string   `json:"mime_type"`
			SizeBytes int64    `json:"size_bytes"`
			Folder    string   `json:"folder"`
			AltText   string   `json:"alt_text"`
			Tags      []string `json:"tags"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			mediaError(c, media.ErrInvalid)
			return
		}
		asset, err := media.NewAsset(input.Filename, input.MIME, input.Folder, input.AltText, input.Tags, input.SizeBytes, adminActor(c))
		if err != nil {
			mediaError(c, err)
			return
		}
		session, err := library.Objects.StartUpload(c, asset.ObjectName, asset.MIME, asset.SizeBytes, adminOrigin)
		if err != nil {
			apperrors.JSON(c, http.StatusBadGateway, apperrors.CodeBadGateway, "No se pudo iniciar la subida. Probá de nuevo en un rato", nil)
			return
		}
		id, err := library.Insert(c, asset)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"id": utils.EncodeID(int(id)), "upload_url": session})
	}
}

// AdminCompleteMediaUploadHandler checks the real bytes before the file can be used.
func AdminCompleteMediaUploadHandler(db *database.DB, library postgresrepo.MediaRepository, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		asset, ok := libraryAsset(c, library)
		if !ok {
			return
		}
		if asset.Status == "ready" {
			c.JSON(http.StatusOK, assetResponse(asset))
			return
		}
		if err := media.Inspect(c, library.Objects, &asset); err != nil {
			if err == media.ErrInvalid {
				if deleteErr := library.Delete(c, asset); deleteErr != nil {
					logger.Warn("media_rejected_cleanup_failed", "asset_id", asset.ID, "error", deleteErr)
				}
			}
			mediaError(c, err)
			return
		}
		duplicate, duplicateErr := library.FindReadyByHash(c, asset.SHA256)
		if err := library.MarkReady(c, asset); err != nil {
			mediaError(c, err)
			return
		}
		asset.Status = "ready"
		_ = writeAudit(c, db, adminActor(c), "media_uploaded", "media_asset", int(asset.ID), gin.H{"filename": asset.Filename, "size_bytes": asset.SizeBytes, "mime_type": asset.MIME})
		response := assetResponse(asset)
		if duplicateErr == nil {
			response["duplicate_of"] = gin.H{"id": utils.EncodeID(int(duplicate.ID)), "filename": duplicate.Filename, "folder": duplicate.Folder}
		}
		c.JSON(http.StatusOK, response)
	}
}

func AdminGetMediaHandler(library postgresrepo.MediaRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		asset, ok := libraryAsset(c, library)
		if !ok {
			return
		}
		usages, err := library.Usages(c, asset.ID)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		asset.UsageCount = len(usages)
		response := assetResponse(asset)
		response["usages"] = usages
		c.JSON(http.StatusOK, response)
	}
}

func AdminUpdateMediaHandler(db *database.DB, library postgresrepo.MediaRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		asset, ok := libraryAsset(c, library)
		if !ok {
			return
		}
		input := struct {
			Folder  *string   `json:"folder"`
			AltText *string   `json:"alt_text"`
			Tags    *[]string `json:"tags"`
		}{&asset.Folder, &asset.AltText, &asset.Tags}
		if err := c.ShouldBindJSON(&input); err != nil || input.Folder == nil || input.AltText == nil || input.Tags == nil {
			mediaError(c, media.ErrInvalid)
			return
		}
		err := asset.Describe(*input.Folder, *input.AltText, *input.Tags)
		if err == nil {
			err = library.Describe(c, asset)
		}
		if err != nil {
			mediaError(c, err)
			return
		}
		_ = writeAudit(c, db, adminActor(c), "media_updated", "media_asset", int(asset.ID), gin.H{"folder": asset.Folder, "tags": asset.Tags})
		c.JSON(http.StatusOK, assetResponse(asset))
	}
}

func AdminDeleteMediaHandler(db *database.DB, library postgresrepo.MediaRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		asset, ok := libraryAsset(c, library)
		if !ok {
			return
		}
		if !library.Enabled() {
			mediaError(c, media.ErrDisabled)
			return
		}
		if err := library.Delete(c, asset); err != nil {
			mediaError(c, err)
			return
		}
		_ = writeAudit(c, db, adminActor(c), "media_deleted", "media_asset", int(asset.ID), gin.H{"filename": asset.Filename})
		c.Status(http.StatusNoContent)
	}
}

// AdminReplaceMediaHandler swaps the asset for another one, everywhere or only
// in the usage sent by the admin.
func AdminReplaceMediaHandler(library postgresrepo.MediaRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		asset, ok := libraryAsset(c, library)
		if !ok {
			return
		}
		var input struct {
			With  string       `json:"with"`
			Usage *media.Usage `json:"usage"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			mediaError(c, media.ErrInvalid)
			return
		}
		replacement, err := assetByPublicID(c, library, input.With)
		if err != nil {
			mediaError(c, err)
			return
		}
		changed, err := library.Replace(c, asset, replacement, input.Usage, func(ctx context.Context, tx pgx.Tx, changed int) error {
			return writeAuditTx(ctx, tx, adminActor(c), "media_replaced", "media_asset", int(asset.ID), gin.H{"with": replacement.ID, "places": changed, "only": input.Usage})
		})
		if err != nil {
			mediaError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"changed": changed})
	}
}

func libraryAsset(c *gin.Context, library postgresrepo.MediaRepository) (media.Asset, bool) {
	asset, err := assetByPublicID(c, library, c.Param("id"))
	if err != nil {
		mediaError(c, err)
		return asset, false
	}
	return asset, true
}

func assetByPublicID(ctx context.Context, library postgresrepo.MediaRepository, raw string) (media.Asset, error) {
	id, err := utils.DecodeID(raw)
	if err != nil || id <= 0 {
		return media.Asset{}, media.ErrNotFound
	}
	return library.Get(ctx, int64(id))
}
