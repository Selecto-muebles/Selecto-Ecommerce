package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestOrderAttributionKeepsIdentifiersOnlyWithConsent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest(http.MethodPost, "/orders", nil)
	context.Request.Header.Set("User-Agent", "Browser")
	input := OrderAttributionInput{UTMSource: "meta", UTMCampaign: "verano", FBCLID: "click", FBC: "fbc", FBP: "fbp"}

	without := orderAttribution(context, &input, time.Now())
	if without.ClientIP != "" || without.ClientUserAgent != "" || without.FBCLID != "" || without.FBC != "" || without.FBP != "" {
		t.Fatalf("identifiers stored without consent: %+v", without)
	}
	if without.UTMSource != "meta" || without.UTMCampaign != "verano" {
		t.Fatalf("campaign lost without consent: %+v", without)
	}
	if none := orderAttribution(context, nil, time.Now()); none.ClientIP != "" || none.ClientUserAgent != "" {
		t.Fatalf("identifiers stored for an order without attribution: %+v", none)
	}

	input.AdsConsent = true
	with := orderAttribution(context, &input, time.Now())
	if with.ClientUserAgent != "Browser" || with.FBCLID != "click" || with.FBC != "fbc" || with.FBP != "fbp" {
		t.Fatalf("identifiers missing with consent: %+v", with)
	}
}
