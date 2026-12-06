package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"Selecto-Ecommerce/internal/domain"
	"Selecto-Ecommerce/internal/shared/money"

	"github.com/jackc/pgx/v5"
)

// StoreSettingsQuerier is satisfied by a pool, a connection or a transaction.
type StoreSettingsQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

const storeSettingsColumns = `support_email, support_whatsapp, support_hours, delivery_timing,
	free_shipping_postal_ranges, out_of_zone_shipping_fee::TEXT`

// LoadStoreSettings reads the single settings row. A database migrated without
// the default row behaves as the default settings (free shipping everywhere).
func LoadStoreSettings(ctx context.Context, db StoreSettingsQuerier) (domain.StoreSettings, error) {
	settings, err := scanStoreSettings(db.QueryRow(ctx, `SELECT `+storeSettingsColumns+` FROM store_settings WHERE id`))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StoreSettings{FreeShippingPostalRanges: []domain.PostalRange{}}, nil
	}
	return settings, err
}

// ReplaceStoreSettings overwrites the whole row inside the caller transaction and
// returns the previous values for the audit log. The row is locked so that two
// concurrent admin saves are serialized.
func ReplaceStoreSettings(ctx context.Context, tx pgx.Tx, settings domain.StoreSettings, actor string) (domain.StoreSettings, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO store_settings (id) VALUES (TRUE) ON CONFLICT (id) DO NOTHING`); err != nil {
		return domain.StoreSettings{}, err
	}
	before, err := scanStoreSettings(tx.QueryRow(ctx, `SELECT `+storeSettingsColumns+` FROM store_settings WHERE id FOR UPDATE`))
	if err != nil {
		return domain.StoreSettings{}, err
	}
	ranges, err := json.Marshal(nonNilRanges(settings.FreeShippingPostalRanges))
	if err != nil {
		return domain.StoreSettings{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE store_settings SET support_email=$1, support_whatsapp=$2, support_hours=$3,
		delivery_timing=$4, free_shipping_postal_ranges=$5, out_of_zone_shipping_fee=$6::NUMERIC,
		updated_at=NOW(), updated_by=$7 WHERE id`,
		settings.SupportEmail, settings.SupportWhatsApp, settings.SupportHours, settings.DeliveryTiming,
		string(ranges), money.Cents(settings.OutOfZoneShippingCents).DecimalString(), actor)
	return before, err
}

func scanStoreSettings(row pgx.Row) (domain.StoreSettings, error) {
	var settings domain.StoreSettings
	var rawRanges []byte
	var fee string
	if err := row.Scan(&settings.SupportEmail, &settings.SupportWhatsApp, &settings.SupportHours,
		&settings.DeliveryTiming, &rawRanges, &fee); err != nil {
		return domain.StoreSettings{}, err
	}
	if err := json.Unmarshal(rawRanges, &settings.FreeShippingPostalRanges); err != nil {
		return domain.StoreSettings{}, err
	}
	settings.FreeShippingPostalRanges = nonNilRanges(settings.FreeShippingPostalRanges)
	cents, err := money.FromDecimalString(fee)
	if err != nil {
		return domain.StoreSettings{}, err
	}
	settings.OutOfZoneShippingCents = int64(cents)
	return settings, nil
}

func nonNilRanges(ranges []domain.PostalRange) []domain.PostalRange {
	if ranges == nil {
		return []domain.PostalRange{}
	}
	return ranges
}
