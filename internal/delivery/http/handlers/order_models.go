package handlers

import (
	"time"

	"Selecto-Ecommerce/internal/shared/utils"
	"Selecto-Ecommerce/internal/shared/validation"
)

type OrderItemInput struct {
	ProductID       utils.PublicID    `json:"product_id" binding:"required"`
	Quantity        int               `json:"quantity" binding:"required"`
	SelectedOptions map[string]string `json:"selected_options,omitempty"`
}

type CreateOrderInput struct {
	Items           []OrderItemInput          `json:"items" binding:"required"`
	ShippingAddress *CreateOrderShippingInput `json:"shipping_address,omitempty"`
	TermsVersion    string                    `json:"terms_version" binding:"required"`
	// Attribution is measurement only: it never takes part in the idempotency
	// hash nor in the validation of the order.
	Attribution *OrderAttributionInput `json:"attribution,omitempty"`
}

type OrderAttributionInput struct {
	UTMSource    string `json:"utm_source"`
	UTMMedium    string `json:"utm_medium"`
	UTMCampaign  string `json:"utm_campaign"`
	UTMContent   string `json:"utm_content"`
	UTMTerm      string `json:"utm_term"`
	UTMID        string `json:"utm_id"`
	FBCLID       string `json:"fbclid"`
	FBC          string `json:"fbc"`
	FBP          string `json:"fbp"`
	LandingPath  string `json:"landing_path"`
	ReferrerHost string `json:"referrer_host"`
	CapturedAt   string `json:"captured_at"`
	// AdsConsent is true only when the customer accepted advertising cookies.
	AdsConsent bool `json:"ads_consent"`
}

type CreateOrderShippingInput struct {
	FirstName             string `json:"first_name"`
	LastName              string `json:"last_name"`
	DNI                   string `json:"dni"`
	StreetAddress         string `json:"street_address"`
	StreetNumber          string `json:"street_number"`
	PostalCode            string `json:"postal_code"`
	Province              string `json:"province"`
	Locality              string `json:"locality"`
	PhoneNumber           string `json:"phone_number"`
	RequestedDeliveryDate string `json:"requested_delivery_date"`
}

type OrderItemResponse struct {
	ID              string            `json:"id"`
	ProductID       string            `json:"product_id"`
	Name            string            `json:"name"`
	Quantity        int               `json:"quantity"`
	Price           float64           `json:"price"`
	OriginalPrice   float64           `json:"original_unit_price"`
	DiscountPercent float64           `json:"discount_percent"`
	Subtotal        float64           `json:"subtotal"`
	TotalSavings    float64           `json:"total_savings"`
	SelectedOptions map[string]string `json:"selected_options"`
}

type OrderResponse struct {
	ID              string                   `json:"id"`
	UserID          int                      `json:"user_id"`
	Status          string                   `json:"status"`
	PaymentStatus   string                   `json:"payment_status"`
	PaymentRecorded *bool                    `json:"payment_recorded,omitempty"`
	Total           float64                  `json:"total"`
	Subtotal        float64                  `json:"subtotal"`
	ShippingFee     float64                  `json:"shipping_fee"`
	CreatedAt       time.Time                `json:"created_at"`
	Items           []OrderItemResponse      `json:"items"`
	ShippingAddress *ShippingAddressResponse `json:"shipping_address,omitempty"`
	Shipment        *ShipmentResponse        `json:"shipment,omitempty"`
}

func (input CreateOrderShippingInput) normalizedProfile() validation.CustomerProfile {
	return validation.NormalizeCustomerProfile(validation.CustomerProfile{
		FirstName: input.FirstName, LastName: input.LastName, DNI: input.DNI,
		StreetAddress: input.StreetAddress, StreetNumber: input.StreetNumber,
		PostalCode: input.PostalCode, Province: input.Province, Locality: input.Locality,
		PhoneNumber: input.PhoneNumber,
	})
}
