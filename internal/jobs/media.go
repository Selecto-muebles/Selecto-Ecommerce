package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/infrastructure/objectstore"
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/service/media"

	"github.com/jackc/pgx/v5"
)

// MediaMigrate copies the files still stored in PostgreSQL to the bucket. It
// deletes nothing and can be repeated. MediaPurge frees the database copies,
// one by one, only after reading the bucket copy back and comparing it.
const (
	MediaMigrate = "media-migrate"
	MediaPurge   = "media-purge"
)

type storedMedia struct {
	label  string
	pick   string // next row to copy: id, bytes, mime, name
	link   string // $1 row, $2 asset
	purge  string // rows with both copies: id, bytes, asset id
	clear  string // $1 row
	folder string
}

var storedMediaSources = []storedMedia{
	{
		label: "product_images", folder: "Productos",
		pick:  `SELECT i.id,i.content,i.mime_type,COALESCE(NULLIF(i.alt_text,''),p.name) FROM product_images i JOIN products p ON p.id=i.product_id WHERE i.asset_id IS NULL AND i.id>$1 ORDER BY i.id LIMIT 1`,
		link:  `UPDATE product_images SET asset_id=$2 WHERE id=$1 AND asset_id IS NULL`,
		purge: `SELECT id,content,asset_id FROM product_images WHERE asset_id IS NOT NULL AND content IS NOT NULL AND id>$1 ORDER BY id LIMIT 1`,
		clear: `UPDATE product_images SET content=NULL WHERE id=$1`,
	},
	{
		label: "product_videos", folder: "Productos",
		pick:  `SELECT v.id,v.content,v.mime_type,COALESCE(NULLIF(v.alt_text,''),p.name) FROM product_videos v JOIN products p ON p.id=v.product_id WHERE v.asset_id IS NULL AND v.id>$1 ORDER BY v.id LIMIT 1`,
		link:  `UPDATE product_videos SET asset_id=$2 WHERE id=$1 AND asset_id IS NULL`,
		purge: `SELECT id,content,asset_id FROM product_videos WHERE asset_id IS NOT NULL AND content IS NOT NULL AND id>$1 ORDER BY id LIMIT 1`,
		clear: `UPDATE product_videos SET content=NULL WHERE id=$1`,
	},
	{
		label: "carousel_images", folder: "Carruseles",
		pick:  `SELECT id,content,mime_type,alt_text FROM carousel_slides WHERE image_asset_id IS NULL AND id>$1 ORDER BY id LIMIT 1`,
		link:  `UPDATE carousel_slides SET image_asset_id=$2 WHERE id=$1 AND image_asset_id IS NULL`,
		purge: `SELECT id,content,image_asset_id FROM carousel_slides WHERE image_asset_id IS NOT NULL AND content IS NOT NULL AND id>$1 ORDER BY id LIMIT 1`,
		clear: `WITH cleared AS (UPDATE carousel_slides SET content=NULL WHERE id=$1) UPDATE carousel_media SET small_content=NULL,small_mime=NULL,large_content=NULL,large_mime=NULL WHERE slide_id=$1`,
	},
	{
		label: "carousel_videos", folder: "Carruseles",
		pick:  `SELECT s.id,m.video_content,'video/mp4',s.title FROM carousel_slides s JOIN carousel_media m ON m.slide_id=s.id WHERE m.video_content IS NOT NULL AND s.video_asset_id IS NULL AND s.id>$1 ORDER BY s.id LIMIT 1`,
		link:  `UPDATE carousel_slides SET video_asset_id=$2 WHERE id=$1 AND video_asset_id IS NULL`,
		purge: `SELECT s.id,m.video_content,s.video_asset_id FROM carousel_slides s JOIN carousel_media m ON m.slide_id=s.id WHERE m.video_content IS NOT NULL AND s.video_asset_id IS NOT NULL AND s.id>$1 ORDER BY s.id LIMIT 1`,
		clear: `UPDATE carousel_media SET video_content=NULL WHERE slide_id=$1`,
	},
}

func runMedia(ctx context.Context, name string, db *database.DB, cfg *config.Config, logger *slog.Logger) error {
	bucket, err := objectstore.New(ctx, cfg.MediaBucket, cfg.MediaStorageEndpoint)
	if err != nil {
		return err
	}
	library := postgresrepo.MediaRepository{Pool: db.Pool, Objects: bucket}
	step := migrateMediaRow
	if name == MediaPurge {
		step = purgeMediaRow
	}
	var failures error
	for _, source := range storedMediaSources {
		done, failed, last := 0, 0, int64(0)
		for {
			id, found, err := step(ctx, library, source, last)
			if !found && err != nil {
				return err
			}
			if !found {
				break
			}
			last = id
			if err != nil {
				failed++
				failures = errors.Join(failures, fmt.Errorf("%s %d: %w", source.label, id, err))
				logger.Error("media_job_row_failed", "job", name, "source", source.label, "row_id", id, "error", err)
				continue
			}
			done++
		}
		logger.Info("media_job_source_completed", "job", name, "source", source.label, "done", done, "failed", failed)
	}
	return failures
}

func migrateMediaRow(ctx context.Context, library postgresrepo.MediaRepository, source storedMedia, after int64) (int64, bool, error) {
	var id int64
	var content []byte
	var mime, label string
	err := library.Pool.QueryRow(ctx, source.pick, after).Scan(&id, &content, &mime, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	// Old rows may declare a type that does not match their bytes.
	if detected := http.DetectContentType(content); detected != mime {
		mime = detected
	}
	asset, err := media.DescribeBytes(strings.ReplaceAll(label, "/", "-"), mime, source.folder, label, content, "migracion-biblioteca")
	if err != nil {
		return id, true, err
	}
	if asset, err = library.StoreBytes(ctx, asset, content); err != nil {
		return id, true, err
	}
	_, err = library.Pool.Exec(ctx, source.link, id, asset.ID)
	return id, true, err
}

func purgeMediaRow(ctx context.Context, library postgresrepo.MediaRepository, source storedMedia, after int64) (int64, bool, error) {
	var id, assetID int64
	var content []byte
	err := library.Pool.QueryRow(ctx, source.purge, after).Scan(&id, &content, &assetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	asset, err := library.Get(ctx, assetID)
	if err != nil {
		return id, true, err
	}
	copied, err := library.Bytes(ctx, asset)
	if err != nil {
		return id, true, err
	}
	if sha256.Sum256(copied) != sha256.Sum256(content) {
		// The slide or photo may point to a newer library file: its old bytes
		// are only dropped when some ready asset holds them.
		digest := sha256.Sum256(content)
		other, err := library.FindReadyByHash(ctx, hex.EncodeToString(digest[:]))
		if err != nil {
			return id, true, errors.New("the bucket copy does not match the database copy")
		}
		if copied, err = library.Bytes(ctx, other); err != nil || sha256.Sum256(copied) != digest {
			return id, true, errors.New("the bucket copy could not be verified")
		}
	}
	_, err = library.Pool.Exec(ctx, source.clear, id)
	return id, true, err
}
