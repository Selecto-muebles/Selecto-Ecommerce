package validation

import (
	"errors"
	"testing"

	"Selecto-Ecommerce/internal/domain"
)

// Every postal code the order accepts must also be quotable, and the other way
// around: before, "C1425ABC" quoted fine but the order rejected it, and
// "14250" passed the order but failed the quote once shipping zones existed.
func TestProfilePostalCodeMatchesShippingQuote(t *testing.T) {
	settings := domain.StoreSettings{FreeShippingPostalRanges: []domain.PostalRange{{From: 1000, To: 1499}}, OutOfZoneShippingCents: 500000}
	for _, raw := range []string{"1425", "C1425ABC", "c 1425 abc", "C1425-ABC", "14250", "123", "C1000", "1425ABC", "0999", "abcd"} {
		profile := NormalizeCustomerProfile(CustomerProfile{
			FirstName: "Ada", LastName: "Lovelace", DNI: "30111222", StreetAddress: "Calle", StreetNumber: "1",
			PostalCode: raw, Province: "Buenos Aires", Locality: "CABA", PhoneNumber: "1112345678",
		})
		profileErr := profile.Validate()
		_, quoteErr := settings.QuoteShipping(profile.PostalCode)
		if (profileErr == nil) != (quoteErr == nil) {
			t.Errorf("%q: profile error %v, quote error %v; they must agree", raw, profileErr, quoteErr)
		}
	}
	profile := NormalizeCustomerProfile(CustomerProfile{PostalCode: " c1425 abc "})
	if profile.PostalCode != "C1425ABC" {
		t.Fatalf("normalized postal code = %q, want C1425ABC", profile.PostalCode)
	}
}

func TestValidateRejectsPostalCodeFromAnotherProvince(t *testing.T) {
	profile := NormalizeCustomerProfile(CustomerProfile{
		FirstName: "Ana", LastName: "Pérez", DNI: "30123456", StreetAddress: "Av. Santa Fe",
		StreetNumber: "1234", PostalCode: "1425", Province: "Córdoba", Locality: "Córdoba", PhoneNumber: "1155556666",
	})
	if err := profile.Validate(); !errors.Is(err, domain.ErrPostalCodeProvinceMismatch) {
		t.Fatalf("Validate() = %v, want ErrPostalCodeProvinceMismatch", err)
	}
	profile.Province = "CABA"
	if err := profile.Validate(); err != nil {
		t.Fatalf("Validate() with the right province = %v", err)
	}
	registration := CustomerProfile{PostalCode: "1425", Province: "Córdoba"}
	if err := registration.ValidateForRegistration(); !errors.Is(err, domain.ErrPostalCodeProvinceMismatch) {
		t.Fatalf("ValidateForRegistration() = %v, want ErrPostalCodeProvinceMismatch", err)
	}
}
