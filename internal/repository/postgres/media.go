package postgres

import (
	"context"
	"errors"
	"fmt"

	"Selecto-Ecommerce/internal/service/media"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MediaRepository keeps the library metadata. Objects is nil when no bucket is
// configured: the store then keeps working with the bytes in PostgreSQL.
type MediaRepository struct {
	Pool    *pgxpool.Pool
	Objects media.ObjectStore
}

func (r MediaRepository) Enabled() bool { return r.Objects != nil }

const mediaColumns = `a.id,a.public_key,a.object_name,a.kind,a.mime_type,a.status,a.filename,a.folder,a.alt_text,a.tags,
 a.size_bytes,a.width,a.height,a.duration_ms,a.sha256,a.created_by,a.created_at`

const mediaUsageCount = `((SELECT COUNT(*) FROM product_images i WHERE i.asset_id=a.id)+(SELECT COUNT(*) FROM product_videos v WHERE v.asset_id=a.id)
 +(SELECT COUNT(*) FROM carousel_slides s WHERE s.image_asset_id=a.id)+(SELECT COUNT(*) FROM carousel_slides s WHERE s.video_asset_id=a.id))::INT`

func scanAsset(row pgx.Row, extra ...any) (media.Asset, error) {
	var a media.Asset
	err := row.Scan(append([]any{&a.ID, &a.PublicKey, &a.ObjectName, &a.Kind, &a.MIME, &a.Status, &a.Filename, &a.Folder, &a.AltText, &a.Tags,
		&a.SizeBytes, &a.Width, &a.Height, &a.DurationMS, &a.SHA256, &a.CreatedBy, &a.CreatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		err = media.ErrNotFound
	}
	return a, err
}

func (r MediaRepository) Insert(ctx context.Context, a media.Asset) (int64, error) {
	var id int64
	err := r.Pool.QueryRow(ctx, `INSERT INTO media_assets(public_key,object_name,kind,mime_type,status,filename,folder,alt_text,tags,size_bytes,width,height,duration_ms,sha256,created_by)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING id`, a.PublicKey, a.ObjectName, a.Kind, a.MIME, a.Status, a.Filename, a.Folder, a.AltText, a.Tags,
		a.SizeBytes, a.Width, a.Height, a.DurationMS, a.SHA256, a.CreatedBy).Scan(&id)
	return id, err
}

func (r MediaRepository) Get(ctx context.Context, id int64) (media.Asset, error) {
	return scanAsset(r.Pool.QueryRow(ctx, `SELECT `+mediaColumns+` FROM media_assets a WHERE a.id=$1`, id))
}

func (r MediaRepository) GetByKey(ctx context.Context, key string) (media.Asset, error) {
	return scanAsset(r.Pool.QueryRow(ctx, `SELECT `+mediaColumns+` FROM media_assets a WHERE a.public_key=$1 AND a.status='ready'`, key))
}

// FindReadyByHash avoids storing the same file twice.
func (r MediaRepository) FindReadyByHash(ctx context.Context, hash string) (media.Asset, error) {
	return scanAsset(r.Pool.QueryRow(ctx, `SELECT `+mediaColumns+` FROM media_assets a WHERE a.sha256=$1 AND a.status='ready' ORDER BY a.id LIMIT 1`, hash))
}

func (r MediaRepository) List(ctx context.Context, f media.Filter) ([]media.Asset, int, error) {
	rows, err := r.Pool.Query(ctx, `SELECT `+mediaColumns+`,`+mediaUsageCount+`,COUNT(*) OVER() FROM media_assets a
 WHERE a.status='ready' AND ($1='' OR a.filename ILIKE '%'||$1||'%' OR a.alt_text ILIKE '%'||$1||'%' OR EXISTS(SELECT 1 FROM UNNEST(a.tags) t WHERE t ILIKE '%'||$1||'%'))
 AND (NOT $2 OR a.folder=$3) AND ($4='' OR $4=ANY(a.tags)) AND ($5='' OR a.kind=$5)
 ORDER BY a.created_at DESC,a.id DESC LIMIT $6 OFFSET $7`, f.Search, f.FolderSet, f.Folder, f.Tag, f.Kind, f.Limit, f.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items, total := []media.Asset{}, 0
	for rows.Next() {
		var usage int
		asset, err := scanAsset(rows, &usage, &total)
		if err != nil {
			return nil, 0, err
		}
		asset.UsageCount = usage
		items = append(items, asset)
	}
	return items, total, rows.Err()
}

type MediaFolder struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func (r MediaRepository) Folders(ctx context.Context) ([]MediaFolder, error) {
	rows, err := r.Pool.Query(ctx, `SELECT folder,COUNT(*)::INT FROM media_assets WHERE status='ready' GROUP BY folder ORDER BY folder=''  DESC,LOWER(folder)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (MediaFolder, error) {
		var folder MediaFolder
		err := row.Scan(&folder.Name, &folder.Count)
		return folder, err
	})
}

func (r MediaRepository) MarkReady(ctx context.Context, a media.Asset) error {
	tag, err := r.Pool.Exec(ctx, `UPDATE media_assets SET status='ready',width=$2,height=$3,duration_ms=$4,sha256=$5,updated_at=NOW() WHERE id=$1 AND status='pending'`,
		a.ID, a.Width, a.Height, a.DurationMS, a.SHA256)
	if err == nil && tag.RowsAffected() != 1 {
		return media.ErrNotFound
	}
	return err
}

func (r MediaRepository) Describe(ctx context.Context, a media.Asset) error {
	tag, err := r.Pool.Exec(ctx, `UPDATE media_assets SET folder=$2,alt_text=$3,tags=$4,updated_at=NOW() WHERE id=$1 AND status='ready'`, a.ID, a.Folder, a.AltText, a.Tags)
	if err == nil && tag.RowsAffected() != 1 {
		return media.ErrNotFound
	}
	return err
}

// Delete removes the record first. PostgreSQL 18 reports RESTRICT as 23001 and
// earlier versions as 23503. The foreign keys are the last guard: an asset
// that a page shows cannot be deleted, even if it was attached a moment ago.
func (r MediaRepository) Delete(ctx context.Context, a media.Asset) error {
	tag, err := r.Pool.Exec(ctx, `DELETE FROM media_assets WHERE id=$1`, a.ID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "23503" || pgErr.Code == "23001") {
		return media.ErrInUse
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return media.ErrNotFound
	}
	if err := r.Objects.Delete(ctx, a.ObjectName); err != nil && !errors.Is(err, media.ErrNotFound) {
		return fmt.Errorf("media record deleted but its file remains: %w", err)
	}
	return nil
}

// AbandonedUploads lists uploads that never finished.
func (r MediaRepository) AbandonedUploads(ctx context.Context, limit int) ([]media.Asset, error) {
	rows, err := r.Pool.Query(ctx, `SELECT `+mediaColumns+` FROM media_assets a WHERE a.status='pending' AND a.created_at<NOW()-INTERVAL '8 days' ORDER BY a.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []media.Asset{}
	for rows.Next() {
		asset, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, asset)
	}
	return items, rows.Err()
}

// StoreBytes saves a file received by the API itself, reusing an identical one.
func (r MediaRepository) StoreBytes(ctx context.Context, asset media.Asset, content []byte) (media.Asset, error) {
	if !r.Enabled() {
		return asset, media.ErrDisabled
	}
	if existing, err := r.FindReadyByHash(ctx, asset.SHA256); err == nil {
		return existing, nil
	} else if !errors.Is(err, media.ErrNotFound) {
		return asset, err
	}
	if err := r.Objects.Put(ctx, asset.ObjectName, asset.MIME, content); err != nil {
		return asset, err
	}
	asset.Status = "ready"
	id, err := r.Insert(ctx, asset)
	asset.ID = id
	return asset, err
}

// Bytes returns a whole object; only images are read this way.
func (r MediaRepository) Bytes(ctx context.Context, a media.Asset) ([]byte, error) {
	if !r.Enabled() {
		return nil, media.ErrDisabled
	}
	return r.Objects.ReadRange(ctx, a.ObjectName, 0, a.SizeBytes)
}
