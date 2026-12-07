package payments

import "testing"

func TestIdentitySamePayment(t *testing.T) {
	cases := []struct {
		name        string
		left, right Identity
		want        bool
	}{
		{"same numeric id", Identity{PaymentID: 1001}, Identity{PaymentID: 1001}, true},
		{"different numeric id", Identity{PaymentID: 1001}, Identity{PaymentID: 1002}, false},
		{"same provider pair", Identity{Provider: "otro-proveedor", ProviderPaymentID: "abc"}, Identity{Provider: "otro-proveedor", ProviderPaymentID: "abc"}, true},
		{"same id on another provider", Identity{Provider: "otro-proveedor", ProviderPaymentID: "55"}, Identity{Provider: "mercadopago", ProviderPaymentID: "55"}, false},
		{"legacy order against provider event", Identity{PaymentID: 55}, Identity{PaymentID: 55, Provider: "mercadopago", ProviderPaymentID: "55"}, true},
		{"legacy order against provider-only event", Identity{PaymentID: 55}, Identity{Provider: "mercadopago", ProviderPaymentID: "55"}, true},
		{"provider pair wins over numeric id", Identity{PaymentID: 55, Provider: "mercadopago", ProviderPaymentID: "55"}, Identity{PaymentID: 55, Provider: "mercadopago", ProviderPaymentID: "56"}, false},
		{"unknown stored identity", Identity{}, Identity{PaymentID: 55}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.left.SamePayment(tc.right); got != tc.want {
				t.Fatalf("SamePayment() = %t, want %t", got, tc.want)
			}
			if got := tc.right.SamePayment(tc.left); got != tc.want {
				t.Fatalf("SamePayment() reversed = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestIdentityKeyMatchesWebhookEventKeys(t *testing.T) {
	if key := (Identity{PaymentID: 900001}).Key(); key != "900001" {
		t.Fatalf("numeric key = %q", key)
	}
	if key := (Identity{PaymentID: 7, Provider: "mercadopago", ProviderPaymentID: "7"}).Key(); key != "mercadopago:7" {
		t.Fatalf("provider key = %q", key)
	}
}
