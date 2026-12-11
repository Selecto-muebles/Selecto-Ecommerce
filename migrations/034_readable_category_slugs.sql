-- Categories created by the legacy product writer (migration 014) or by the admin
-- fallback got opaque slugs such as categoria-2e0e42…; the storefront shows them
-- in /?category=… and in the sitemap. Give them a readable slug derived from the
-- name, and make the legacy trigger derive readable slugs from now on.
-- Fail fast instead of queueing order traffic behind a long-held lock; the deploy retries.
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION category_slug_from_name(value TEXT) RETURNS TEXT LANGUAGE sql IMMUTABLE AS $$
    SELECT BTRIM(LEFT(BTRIM(REGEXP_REPLACE(
        TRANSLATE(LOWER(BTRIM(value)), 'áàäâãåéèëêíìïîóòöôõúùüûñç', 'aaaaaaeeeeiiiiooooouuuunc'),
        '[^a-z0-9]+', '-', 'g'), '-'), 100), '-')
$$;

WITH candidates AS (
    SELECT id, category_slug_from_name(name) AS readable
    FROM categories
    WHERE slug ~ '^categoria-[0-9a-z]{8,}$'
), ranked AS (
    SELECT id, readable, ROW_NUMBER() OVER (PARTITION BY readable ORDER BY id) AS position
    FROM candidates
    WHERE readable ~ '^[a-z0-9]+(-[a-z0-9]+)*$'
)
UPDATE categories c
SET slug = r.readable, updated_at = NOW()
FROM ranked r
WHERE c.id = r.id
  AND r.position = 1
  AND NOT EXISTS (SELECT 1 FROM categories other WHERE other.slug = r.readable);

CREATE OR REPLACE FUNCTION sync_product_category() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    normalized TEXT;
    category_name TEXT;
    readable TEXT;
BEGIN
    IF (TG_OP = 'INSERT' AND NEW.category_id IS NOT NULL)
       OR (TG_OP = 'UPDATE' AND NEW.category_id IS DISTINCT FROM OLD.category_id AND NEW.category_id IS NOT NULL) THEN
        SELECT name INTO STRICT category_name FROM categories WHERE id = NEW.category_id;
        NEW.category := category_name;
    ELSE
        normalized := LOWER(BTRIM(NEW.category));
        IF normalized = '' THEN
            NEW.category_id := NULL;
            NEW.category := '';
        ELSE
            readable := category_slug_from_name(NEW.category);
            IF readable !~ '^[a-z0-9]+(-[a-z0-9]+)*$'
               OR EXISTS (SELECT 1 FROM categories WHERE slug = readable AND LOWER(BTRIM(name)) <> normalized) THEN
                -- Names without letters or digits, or whose readable slug is taken,
                -- keep the deterministic hash slug.
                readable := 'categoria-' || MD5(normalized);
            END IF;
            INSERT INTO categories(name, slug)
            VALUES (BTRIM(NEW.category), readable)
            ON CONFLICT (LOWER(BTRIM(name))) DO UPDATE SET name = categories.name
            RETURNING id, name INTO NEW.category_id, NEW.category;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
