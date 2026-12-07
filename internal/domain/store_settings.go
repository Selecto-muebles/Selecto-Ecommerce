package domain

import (
	"errors"
	"fmt"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	MinPostalCode              = 1000
	MaxPostalCode              = 9999
	MaxFreeShippingRanges      = 50
	MaxOutOfZoneShippingCents  = 100_000_000 // $ 1.000.000,00
	MaxSupportHoursLength      = 120
	MaxDeliveryTimingLength    = 160
	minSupportWhatsAppDigits   = 10
	maxSupportWhatsAppDigits   = 15
	ShippingCurrency           = "ARS"
	maxRawPostalCodeCharacters = 16
)

var ErrInvalidPostalCode = errors.New("postal code must contain 4 digits (for example 1425 or C1425ABC)")

// PostalRange is an inclusive range of 4-digit Argentine postal codes.
type PostalRange struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// StoreSettings is the single row of commercial data editable from the admin.
// Money is kept in cents; the JSON layer converts it to pesos with 2 decimals.
type StoreSettings struct {
	SupportEmail             string
	SupportWhatsApp          string
	SupportHours             string
	DeliveryTiming           string
	FreeShippingPostalRanges []PostalRange
	OutOfZoneShippingCents   int64
}

// Normalize trims the free-text fields and sorts the ranges so that equal
// settings always serialize the same way.
func (settings StoreSettings) Normalize() StoreSettings {
	settings.SupportEmail = strings.TrimSpace(settings.SupportEmail)
	settings.SupportWhatsApp = strings.TrimSpace(settings.SupportWhatsApp)
	settings.SupportHours = strings.TrimSpace(settings.SupportHours)
	settings.DeliveryTiming = strings.TrimSpace(settings.DeliveryTiming)
	ranges := make([]PostalRange, len(settings.FreeShippingPostalRanges))
	copy(ranges, settings.FreeShippingPostalRanges)
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].From == ranges[j].From {
			return ranges[i].To < ranges[j].To
		}
		return ranges[i].From < ranges[j].From
	})
	settings.FreeShippingPostalRanges = ranges
	return settings
}

// Validate expects normalized settings and returns a message safe for clients.
func (settings StoreSettings) Validate() error {
	if settings.SupportEmail != "" {
		address, err := mail.ParseAddress(settings.SupportEmail)
		if err != nil || address.Address != settings.SupportEmail || len(settings.SupportEmail) > 254 {
			return errors.New("support_email must be empty or a valid email address")
		}
	}
	if settings.SupportWhatsApp != "" && !onlyDigits(settings.SupportWhatsApp, minSupportWhatsAppDigits, maxSupportWhatsAppDigits) {
		return errors.New("support_whatsapp must be empty or contain 10 to 15 digits including the country code")
	}
	if utf8.RuneCountInString(settings.SupportHours) > MaxSupportHoursLength {
		return fmt.Errorf("support_hours cannot exceed %d characters", MaxSupportHoursLength)
	}
	if utf8.RuneCountInString(settings.DeliveryTiming) > MaxDeliveryTimingLength {
		return fmt.Errorf("delivery_timing cannot exceed %d characters", MaxDeliveryTimingLength)
	}
	if len(settings.FreeShippingPostalRanges) > MaxFreeShippingRanges {
		return fmt.Errorf("free_shipping_postal_ranges cannot contain more than %d ranges", MaxFreeShippingRanges)
	}
	for index, current := range settings.FreeShippingPostalRanges {
		if current.From < MinPostalCode || current.To > MaxPostalCode || current.From > current.To {
			return errors.New("each postal range must satisfy 1000 <= from <= to <= 9999")
		}
		if index > 0 && current.From <= settings.FreeShippingPostalRanges[index-1].To {
			return errors.New("free_shipping_postal_ranges cannot overlap")
		}
	}
	if settings.OutOfZoneShippingCents < 0 || settings.OutOfZoneShippingCents > MaxOutOfZoneShippingCents {
		return errors.New("out_of_zone_shipping_fee must be between 0 and 1000000")
	}
	return nil
}

// ShippingQuote is the backend decision for one destination.
type ShippingQuote struct {
	PostalCode string
	Free       bool
	FeeCents   int64
}

// QuoteShipping applies the single shipping rule. Without ranges every
// destination ships free, which is the historical behaviour (prices already
// include delivery). With ranges, destinations outside every range pay the
// configured fee.
func (settings StoreSettings) QuoteShipping(rawPostalCode string) (ShippingQuote, error) {
	code, err := NormalizePostalCode(rawPostalCode)
	if err != nil {
		return ShippingQuote{}, err
	}
	quote := ShippingQuote{PostalCode: strconv.Itoa(code), Free: true}
	if len(settings.FreeShippingPostalRanges) == 0 {
		return quote, nil
	}
	for _, current := range settings.FreeShippingPostalRanges {
		if code >= current.From && code <= current.To {
			return quote, nil
		}
	}
	quote.FeeCents = settings.OutOfZoneShippingCents
	quote.Free = quote.FeeCents == 0
	return quote, nil
}

// OrderShippingCents decides the fee charged with an order. Settings without
// ranges never inspect the postal code, so historical orders keep validating
// exactly as before.
func (settings StoreSettings) OrderShippingCents(rawPostalCode string) (int64, error) {
	if len(settings.FreeShippingPostalRanges) == 0 {
		return 0, nil
	}
	quote, err := settings.QuoteShipping(rawPostalCode)
	if err != nil {
		return 0, err
	}
	return quote.FeeCents, nil
}

// NormalizePostalCode accepts a 4-digit postal code or an Argentine CPA
// (one letter, 4 digits, 3 letters, for example C1425ABC) and returns its
// 4 numeric digits.
func NormalizePostalCode(raw string) (int, error) {
	if len(raw) > maxRawPostalCodeCharacters {
		return 0, ErrInvalidPostalCode
	}
	value := strings.ToUpper(strings.Join(strings.Fields(raw), ""))
	value = strings.ReplaceAll(value, "-", "")
	digits := value
	if len(value) == 8 && isLetter(value[0]) && isLetter(value[5]) && isLetter(value[6]) && isLetter(value[7]) {
		digits = value[1:5]
	}
	if !onlyDigits(digits, 4, 4) {
		return 0, ErrInvalidPostalCode
	}
	code, _ := strconv.Atoi(digits)
	if code < MinPostalCode || code > MaxPostalCode {
		return 0, ErrInvalidPostalCode
	}
	return code, nil
}

func isLetter(value byte) bool { return value >= 'A' && value <= 'Z' }

func onlyDigits(value string, minLength, maxLength int) bool {
	if len(value) < minLength || len(value) > maxLength {
		return false
	}
	for _, current := range value {
		if current < '0' || current > '9' {
			return false
		}
	}
	return true
}
