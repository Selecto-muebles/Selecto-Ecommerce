package domain

import "testing"

// The storefront repeats these cases in
// src/features/auth/adapters/provincePostal.test.ts: keep both lists equal.
var postalProvinceCases = []struct {
	postalCode string
	province   string
	matches    bool
}{
	{"1425", "Ciudad Autónoma de Buenos Aires", true},
	{"C1425ABC", "CABA", true},
	{"1425", "Capital Federal", true},
	{"1425", "Buenos Aires", true},
	{"1900", "Provincia de Buenos Aires", true},
	{"7600", "Buenos Aires", true},
	{"B1900ABC", "Buenos Aires", true},
	{"5000", "Córdoba", true},
	{"2400", "cordoba", true},
	{"X5000ABC", "Córdoba", true},
	{"2000", "Santa Fe", true},
	{"2820", "Entre Ríos", true},
	{"5500", "Mendoza", true},
	{"8300", "Neuquén", true},
	{"8400", "Río Negro", true},
	{"9410", "Tierra del Fuego, Antártida e Islas del Atlántico Sur", true},
	{"4000", "Tucumán", true},
	{"3300", "Misiones", true},
	{"1425", "Tierra del fuego", false},
	{"1425", "Córdoba", false},
	{"C1425ABC", "Buenos Aires", true},
	{"C1425ABC", "Córdoba", false},
	{"X5000ABC", "CABA", false},
	{"9410", "CABA", false},
	{"5500", "Misiones", false},
	{"8300", "Salta", false},
	{"1425", "Provincia inventada", true},
	{"1425", "", true},
}

func TestPostalCodeMatchesProvince(t *testing.T) {
	for _, current := range postalProvinceCases {
		if got := PostalCodeMatchesProvince(current.postalCode, current.province); got != current.matches {
			t.Errorf("PostalCodeMatchesProvince(%q, %q) = %v, want %v", current.postalCode, current.province, got, current.matches)
		}
	}
}
