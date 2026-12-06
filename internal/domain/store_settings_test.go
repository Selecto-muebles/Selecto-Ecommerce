package domain

import (
	"strings"
	"testing"
)

func TestQuoteShippingWithoutRangesIsFreeEverywhere(t *testing.T) {
	settings := StoreSettings{OutOfZoneShippingCents: 500000}
	for _, code := range []string{"1425", "9410", "C1425ABC"} {
		quote, err := settings.QuoteShipping(code)
		if err != nil || !quote.Free || quote.FeeCents != 0 {
			t.Fatalf("%s: quote=%+v err=%v, want free", code, quote, err)
		}
		fee, err := settings.OrderShippingCents(code)
		if err != nil || fee != 0 {
			t.Fatalf("%s: order fee=%d err=%v, want 0", code, fee, err)
		}
	}
	// Without ranges the order never inspects the postal code, exactly as before.
	if fee, err := settings.OrderShippingCents("12345678"); err != nil || fee != 0 {
		t.Fatalf("order fee without ranges = %d, %v", fee, err)
	}
}

func TestQuoteShippingInsideAndOutsideRanges(t *testing.T) {
	settings := StoreSettings{
		FreeShippingPostalRanges: []PostalRange{{From: 1000, To: 1499}, {From: 1600, To: 1699}},
		OutOfZoneShippingCents:   1250050,
	}
	cases := map[string]struct {
		postal string
		free   bool
		fee    int64
	}{
		"inside first range":  {"1425", true, 0},
		"range bounds":        {"1499", true, 0},
		"between ranges":      {"1500", false, 1250050},
		"CPA inside":          {"C1425ABC", true, 0},
		"CPA lower case":      {"b1636 abc", true, 0},
		"outside every range": {"9410", false, 1250050},
	}
	for name, tc := range cases {
		quote, err := settings.QuoteShipping(tc.postal)
		if err != nil || quote.Free != tc.free || quote.FeeCents != tc.fee {
			t.Fatalf("%s: quote=%+v err=%v", name, quote, err)
		}
	}
	quote, _ := settings.QuoteShipping("C1425ABC")
	if quote.PostalCode != "1425" {
		t.Fatalf("CPA normalized to %q, want 1425", quote.PostalCode)
	}
	if fee, err := settings.OrderShippingCents("9410"); err != nil || fee != 1250050 {
		t.Fatalf("order fee outside = %d, %v", fee, err)
	}
}

func TestQuoteShippingOutOfZoneWithZeroFeeIsFree(t *testing.T) {
	settings := StoreSettings{FreeShippingPostalRanges: []PostalRange{{From: 1000, To: 1000}}}
	quote, err := settings.QuoteShipping("5000")
	if err != nil || !quote.Free || quote.FeeCents != 0 {
		t.Fatalf("quote=%+v err=%v", quote, err)
	}
}

func TestNormalizePostalCodeRejectsInvalidValues(t *testing.T) {
	for _, raw := range []string{"", "abc", "999", "0999", "14250", "C1425AB", "11425ABC", "C14X5ABC", strings.Repeat("1", 40)} {
		if _, err := NormalizePostalCode(raw); err == nil {
			t.Fatalf("NormalizePostalCode(%q) accepted an invalid postal code", raw)
		}
	}
	settings := StoreSettings{FreeShippingPostalRanges: []PostalRange{{From: 1000, To: 2000}}}
	if _, err := settings.OrderShippingCents("14250"); err == nil {
		t.Fatal("an order with ranges accepted a postal code that cannot be classified")
	}
}

func TestStoreSettingsValidation(t *testing.T) {
	valid := StoreSettings{
		SupportEmail: "ventas@example.com", SupportWhatsApp: "5491122334455",
		SupportHours: "Lunes a viernes", DeliveryTiming: "Entre 3 y 7 días hábiles",
		FreeShippingPostalRanges: []PostalRange{{From: 1600, To: 1700}, {From: 1000, To: 1499}},
		OutOfZoneShippingCents:   100_000_000,
	}.Normalize()
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if valid.FreeShippingPostalRanges[0].From != 1000 {
		t.Fatalf("ranges were not sorted: %+v", valid.FreeShippingPostalRanges)
	}
	if err := (StoreSettings{}).Validate(); err != nil {
		t.Fatalf("default settings rejected: %v", err)
	}
	tooMany := make([]PostalRange, 0, MaxFreeShippingRanges+1)
	for i := 0; i <= MaxFreeShippingRanges; i++ {
		tooMany = append(tooMany, PostalRange{From: 1000 + i*10, To: 1000 + i*10 + 5})
	}
	invalid := map[string]StoreSettings{
		"overlapping ranges":   {FreeShippingPostalRanges: []PostalRange{{From: 1000, To: 1500}, {From: 1500, To: 1600}}},
		"nested ranges":        {FreeShippingPostalRanges: []PostalRange{{From: 1000, To: 2000}, {From: 1200, To: 1300}}},
		"inverted range":       {FreeShippingPostalRanges: []PostalRange{{From: 2000, To: 1000}}},
		"range below 1000":     {FreeShippingPostalRanges: []PostalRange{{From: 999, To: 1000}}},
		"range above 9999":     {FreeShippingPostalRanges: []PostalRange{{From: 9000, To: 10000}}},
		"too many ranges":      {FreeShippingPostalRanges: tooMany},
		"email with name":      {SupportEmail: "Ventas <ventas@example.com>"},
		"email without domain": {SupportEmail: "ventas"},
		"whatsapp with plus":   {SupportWhatsApp: "+5491122334455"},
		"whatsapp too short":   {SupportWhatsApp: "123456789"},
		"long support hours":   {SupportHours: strings.Repeat("h", MaxSupportHoursLength+1)},
		"long delivery timing": {DeliveryTiming: strings.Repeat("d", MaxDeliveryTimingLength+1)},
		"negative fee":         {OutOfZoneShippingCents: -1},
		"fee above limit":      {OutOfZoneShippingCents: MaxOutOfZoneShippingCents + 1},
	}
	for name, settings := range invalid {
		if err := settings.Normalize().Validate(); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	accents := StoreSettings{SupportHours: strings.Repeat("á", MaxSupportHoursLength)}
	if err := accents.Validate(); err != nil {
		t.Fatalf("length must count characters, not bytes: %v", err)
	}
}
