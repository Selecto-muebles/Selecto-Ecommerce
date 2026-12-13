package serviceauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SignatureV2Header carries the signature that also covers the method and the
// path with its query. The legacy X-Service-Signature only covered the
// timestamp and the body, so a signed GET could be replayed for five minutes
// against any other route with an empty body. Payments must use the same
// format (selecto-payments, internal/shared/serviceauth).
const SignatureV2Header = "X-Service-Signature-V2"

func AddHeaders(req *http.Request, secret string, body []byte, requestID, correlationID string) {
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("X-Service-Name", "selecto-ecommerce")
	req.Header.Set("X-Service-Timestamp", timestamp)
	// Both signatures travel during the rollout, so either service can be
	// deployed first. The legacy one goes away once both verify v2.
	req.Header.Set("X-Service-Signature", "sha256="+Signature(secret, timestamp, body))
	req.Header.Set(SignatureV2Header, "sha256="+SignatureV2(secret, req.Method, req.URL.RequestURI(), timestamp, body))
	req.Header.Set("X-Request-ID", requestID)
	req.Header.Set("X-Correlation-ID", correlationID)
}

// Signature is the legacy format: HMAC(timestamp "." body).
func Signature(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// SignatureV2 is HMAC("v2\n" METHOD "\n" path?query "\n" timestamp "\n" body).
func SignatureV2(secret, method, requestURI, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v2\n" + strings.ToUpper(method) + "\n" + requestURI + "\n" + timestamp + "\n"))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
