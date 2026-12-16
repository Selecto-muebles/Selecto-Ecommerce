-- Additive: files live in Cloud Storage and only their metadata stays here.
-- Existing photos and clips keep their bytes until the media job moves them.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS media_assets (
    id BIGSERIAL PRIMARY KEY,
    public_key TEXT NOT NULL UNIQUE CHECK (public_key ~ '^[A-Za-z0-9_-]{22}$'),
    object_name TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL CHECK (kind IN ('image', 'video')),
    mime_type TEXT NOT NULL CHECK (mime_type IN ('image/jpeg', 'image/png', 'image/webp', 'video/mp4')),
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'ready')),
    filename TEXT NOT NULL CHECK (CHAR_LENGTH(filename) BETWEEN 1 AND 180),
    folder TEXT NOT NULL DEFAULT '' CHECK (CHAR_LENGTH(folder) <= 80),
    alt_text TEXT NOT NULL DEFAULT '' CHECK (CHAR_LENGTH(alt_text) <= 180),
    tags TEXT[] NOT NULL DEFAULT '{}' CHECK (CARDINALITY(tags) <= 20),
    size_bytes BIGINT NOT NULL CHECK (size_bytes BETWEEN 1 AND 104857600),
    width INTEGER NOT NULL DEFAULT 0,
    height INTEGER NOT NULL DEFAULT 0,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    sha256 TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_media_assets_recent ON media_assets (status, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_media_assets_sha ON media_assets (sha256) WHERE sha256 <> '';

ALTER TABLE product_images ADD COLUMN IF NOT EXISTS asset_id BIGINT REFERENCES media_assets(id) ON DELETE RESTRICT;
ALTER TABLE product_images ALTER COLUMN content DROP NOT NULL;
ALTER TABLE product_images DROP CONSTRAINT IF EXISTS product_images_size_bytes_check;
ALTER TABLE product_images ADD CONSTRAINT product_images_size_bytes_check CHECK (size_bytes BETWEEN 1 AND 104857600);
ALTER TABLE product_images ADD CONSTRAINT product_images_has_source CHECK (content IS NOT NULL OR asset_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS idx_product_images_asset ON product_images (asset_id) WHERE asset_id IS NOT NULL;

ALTER TABLE product_videos ADD COLUMN IF NOT EXISTS asset_id BIGINT REFERENCES media_assets(id) ON DELETE RESTRICT;
ALTER TABLE product_videos ALTER COLUMN content DROP NOT NULL;
ALTER TABLE product_videos DROP CONSTRAINT IF EXISTS product_videos_size_bytes_check;
ALTER TABLE product_videos ADD CONSTRAINT product_videos_size_bytes_check CHECK (size_bytes BETWEEN 1 AND 104857600);
ALTER TABLE product_videos ADD CONSTRAINT product_videos_has_source CHECK (content IS NOT NULL OR asset_id IS NOT NULL);
CREATE INDEX IF NOT EXISTS idx_product_videos_asset ON product_videos (asset_id) WHERE asset_id IS NOT NULL;

ALTER TABLE carousel_slides ADD COLUMN IF NOT EXISTS image_asset_id BIGINT REFERENCES media_assets(id) ON DELETE RESTRICT;
ALTER TABLE carousel_slides ADD COLUMN IF NOT EXISTS video_asset_id BIGINT REFERENCES media_assets(id) ON DELETE RESTRICT;
ALTER TABLE carousel_slides ALTER COLUMN content DROP NOT NULL;
ALTER TABLE carousel_slides DROP CONSTRAINT IF EXISTS carousel_slides_mime_type_check;
ALTER TABLE carousel_slides ADD CONSTRAINT carousel_slides_mime_type_check CHECK (mime_type IN ('image/jpeg', 'image/png', 'image/webp'));
ALTER TABLE carousel_slides ADD CONSTRAINT carousel_slides_has_source CHECK (content IS NOT NULL OR image_asset_id IS NOT NULL);
