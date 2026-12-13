package serviceauth

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// The same vector is asserted in selecto-payments: if either side changes the
// format, both tests fail instead of the services silently rejecting each other.
const signatureV2Vector = "9a70ac450b3ea0f92241308b38e65327e2da3b687e8f2b22e15184f277541b7f"

func TestSignatureV2MatchesPaymentsVector(t *testing.T) {
	got := SignatureV2("shared-test-secret", "post", "/payments/webhook?x=1", "1700000000", []byte(`{"ok":true}`))
	if got != signatureV2Vector {
		t.Fatalf("SignatureV2 = %s, want %s", got, signatureV2Vector)
	}
}

func TestAddHeadersSignsMethodAndPath(t *testing.T) {
	req := httptest.NewRequest("GET", "https://payments.example/internal/admin/payments?page=2", nil)
	AddHeaders(req, "shared-test-secret", nil, "req", "corr")
	ts := req.Header.Get("X-Service-Timestamp")
	want := "sha256=" + SignatureV2("shared-test-secret", "GET", "/internal/admin/payments?page=2", ts, nil)
	if req.Header.Get(SignatureV2Header) != want {
		t.Fatalf("v2 header = %q, want %q", req.Header.Get(SignatureV2Header), want)
	}
	if !strings.HasPrefix(req.Header.Get("X-Service-Signature"), "sha256=") {
		t.Fatal("legacy signature missing during the rollout")
	}
	other := SignatureV2("shared-test-secret", "POST", "/internal/admin/marketplace/start", ts, nil)
	if "sha256="+other == want {
		t.Fatal("a signed GET is valid for another route")
	}
}
