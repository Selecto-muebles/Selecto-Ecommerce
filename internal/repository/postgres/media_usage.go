package postgres

import (
	"context"
	"errors"

	"Selecto-Ecommerce/internal/service/media"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/jackc/pgx/v5"
)

// Usages lists every place that shows the asset.
func (r MediaRepository) Usages(ctx context.Context, id int64) ([]media.Usage, error) {
	rows, err := r.Pool.Query(ctx, `SELECT 'product_image',i.id,p.id,p.name,p.active AND p.archived_at IS NULL FROM product_images i JOIN products p ON p.id=i.product_id WHERE i.asset_id=$1
 UNION ALL SELECT 'product_video',v.id,p.id,p.name,p.active AND p.archived_at IS NULL FROM product_videos v JOIN products p ON p.id=v.product_id WHERE v.asset_id=$1
 UNION ALL SELECT 'carousel_image',s.id::INT,s.id::INT,s.title,s.active FROM carousel_slides s WHERE s.image_asset_id=$1
 UNION ALL SELECT 'carousel_video',s.id::INT,s.id::INT,s.title,s.active FROM carousel_slides s WHERE s.video_asset_id=$1 ORDER BY 1,4,2`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []media.Usage{}
	for rows.Next() {
		var usage media.Usage
		var rowID, ownerID int
		if err := rows.Scan(&usage.Kind, &rowID, &ownerID, &usage.Label, &usage.Published); err != nil {
			return nil, err
		}
		usage.ID = utils.EncodeID(rowID)
		items = append(items, usage)
	}
	return items, rows.Err()
}

// Replace swaps one asset for another, everywhere or in a single place. Product
// photos get a new ID because their public address is cached forever; carousel
// slides get a new version for the same reason.
func (r MediaRepository) Replace(ctx context.Context, from, to media.Asset, only *media.Usage, audit func(context.Context, pgx.Tx, int) error) (int, error) {
	if from.Kind != to.Kind || to.Status != "ready" || from.ID == to.ID {
		return 0, media.ErrInvalid
	}
	kind, rowID := "", 0
	if only != nil {
		id, err := utils.DecodePublicID(only.ID)
		if err != nil {
			return 0, media.ErrInvalid
		}
		kind, rowID = only.Kind, id
	}
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(731402027)"); err != nil {
		return 0, err
	}
	table := "product_images"
	productKind := "product_image"
	carouselKind, column := "carousel_image", "image_asset_id"
	if from.Kind == "video" {
		table, productKind, carouselKind, column = "product_videos", "product_video", "carousel_video", "video_asset_id"
	}
	changed := int64(0)
	if kind == "" || kind == productKind {
		tag, err := tx.Exec(ctx, `WITH previous AS (DELETE FROM `+table+` WHERE asset_id=$1 AND ($2=0 OR id=$2) RETURNING product_id,alt_text,sort_order)
 INSERT INTO `+table+`(product_id,mime_type,alt_text,sort_order,size_bytes,asset_id) SELECT product_id,$3,alt_text,sort_order,$4,$5 FROM previous`,
			from.ID, rowID, to.MIME, to.SizeBytes, to.ID)
		if err != nil {
			return 0, err
		}
		changed += tag.RowsAffected()
	}
	if kind == "" || kind == carouselKind {
		mime := ""
		if from.Kind == "image" {
			mime = ",mime_type=$4"
		}
		args := []any{from.ID, rowID, to.ID}
		if mime != "" {
			args = append(args, to.MIME)
		}
		tag, err := tx.Exec(ctx, `UPDATE carousel_slides SET `+column+`=$3,version=version+1,updated_at=NOW()`+mime+` WHERE `+column+`=$1 AND ($2=0 OR id=$2)`, args...)
		if err != nil {
			return 0, err
		}
		changed += tag.RowsAffected()
	}
	if changed == 0 {
		return 0, media.ErrNotFound
	}
	if err := audit(ctx, tx, int(changed)); err != nil {
		return 0, err
	}
	return int(changed), tx.Commit(ctx)
}

// AssetOfProductMedia returns the asset behind a product photo or clip, or
// ErrNotFound when its bytes are still in PostgreSQL.
func (r MediaRepository) AssetOfProductMedia(ctx context.Context, table string, id int) (media.Asset, error) {
	if table != "product_images" && table != "product_videos" {
		return media.Asset{}, errors.New("unknown media table")
	}
	return scanAsset(r.Pool.QueryRow(ctx, `SELECT `+mediaColumns+` FROM `+table+` m JOIN media_assets a ON a.id=m.asset_id WHERE m.id=$1`, id))
}
