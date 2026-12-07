package payments

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"Selecto-Ecommerce/internal/domain"
	"Selecto-Ecommerce/internal/shared/money"
)

func NormalizeStatus(value string) (string, error) {
	status := strings.TrimSpace(value)
	if status == "" {
		return "paid", nil
	}
	switch status {
	case "paid", "failed", "cancelled", StatusSellerMismatch:
		return status, nil
	default:
		return "", errors.New("invalid status")
	}
}

func AmountMatches(received *float64, expected money.Cents) bool {
	if received == nil || math.IsNaN(*received) || math.IsInf(*received, 0) || *received < 0 {
		return false
	}
	amount, err := money.FromFloat(*received)
	return err == nil && amount == expected
}

func CanRecoverPaidOrder(status domain.OrderStatus, hasActivePreference bool) bool {
	return hasActivePreference && (status == domain.OrderStatusFailed || status == domain.OrderStatusCancelled)
}

// Reasons why an approved payment is parked for manual review instead of being
// applied to its order.
const (
	ReviewDuplicatePayment     = "duplicate_payment"
	ReviewPaidStockUnavailable = "paid_stock_unavailable"
	ReviewAmountMismatch       = "amount_mismatch"
	ReviewPaidOnCancelledOrder = "paid_on_cancelled_order"
	// ReviewShipmentCancelled flags a paid order whose delivery was cancelled:
	// the customer must be refunded or the order delivered some other way.
	ReviewShipmentCancelled = "shipment_cancelled"
	// ReviewSellerMismatch flags an approved payment of one of our orders that
	// another Mercado Pago account collected: the order is not paid to the store.
	ReviewSellerMismatch = "seller_mismatch"
	// StatusSellerMismatch is how the payments service reports that payment.
	StatusSellerMismatch        = "seller_mismatch"
	legacyProviderWithoutPrefix = "mercadopago"
)

// Identity names one payment as reported by the payments service: the provider
// pair when present, otherwise the legacy numeric Mercado Pago identifier.
type Identity struct {
	PaymentID         int64
	Provider          string
	ProviderPaymentID string
}

func (i Identity) Known() bool {
	return i.PaymentID > 0 || (i.Provider != "" && i.ProviderPaymentID != "")
}

// Key is the stable text form used to deduplicate events and reviews.
func (i Identity) Key() string {
	if i.Provider != "" {
		return i.Provider + ":" + i.ProviderPaymentID
	}
	return strconv.FormatInt(i.PaymentID, 10)
}

// SamePayment reports whether both identities name the same payment. Records
// written before provider identities existed only carry the numeric identifier,
// which always belonged to Mercado Pago.
func (i Identity) SamePayment(other Identity) bool {
	if !i.Known() || !other.Known() {
		return false
	}
	leftProvider, leftID := i.providerPair()
	rightProvider, rightID := other.providerPair()
	return leftProvider == rightProvider && leftID == rightID
}

func (i Identity) providerPair() (string, string) {
	if i.Provider != "" && i.ProviderPaymentID != "" {
		return i.Provider, i.ProviderPaymentID
	}
	return legacyProviderWithoutPrefix, strconv.FormatInt(i.PaymentID, 10)
}
