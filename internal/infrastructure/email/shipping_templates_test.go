package email

import (
	"strings"
	"testing"
)

func TestOrderCreatedMailShowsShippingOnlyWhenCharged(t *testing.T) {
	_, withoutShipping, err := Render("order_created", []byte(`{"order_id":"ABC","total":"$ 37.98","url":"https://example.test"}`))
	if err != nil || !strings.Contains(withoutShipping, "Total de productos: $ 37.98") || strings.Contains(withoutShipping, "Envío") {
		t.Fatalf("order mail without shipping changed: %v", err)
	}
	_, withShipping, err := Render("order_created", []byte(`{"order_id":"ABC","total":"$ 2500.50","subtotal":"$ 1000.00","shipping_fee":"$ 1500.50","url":"https://example.test"}`))
	if err != nil || !strings.Contains(withShipping, "Productos: $ 1000.00") || !strings.Contains(withShipping, "Envío a domicilio: $ 1500.50") || !strings.Contains(withShipping, "Total: $ 2500.50") {
		t.Fatalf("order mail with shipping = %v", err)
	}
}

func TestPurchaseReceiptAddsShippingRow(t *testing.T) {
	base := PurchaseReceipt{TotalCents: 100000, Lines: []PurchaseReceiptLine{{Name: "Barra", Quantity: 1, UnitPriceCents: 100000, LineTotalCents: 100000}}}
	free := renderPurchaseReceipt("ABC", "https://example.test", "", base)
	if strings.Contains(free, "Envío a domicilio") || !strings.Contains(free, "El costo de envío se coordina por separado.") {
		t.Fatal("receipt without shipping changed")
	}
	base.ShippingCents, base.TotalCents = 150050, 250050
	charged := renderPurchaseReceipt("ABC", "https://example.test", "", base)
	if !strings.Contains(charged, "Envío a domicilio") || !strings.Contains(charged, "$ 1.500,50") || !strings.Contains(charged, "$ 2.500,50") || !strings.Contains(charged, "incluye el envío") {
		t.Fatal("receipt with shipping is missing the shipping row or total")
	}
}
