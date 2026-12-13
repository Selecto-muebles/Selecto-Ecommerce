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

// SignatureV2Header carries the signature that covers the method, the path
// with its query, the timestamp and the body. The former X-Service-Signature
// only covered the timestamp and the body, so a signed GET could be replayed
// for five minutes against any other route with an empty body. Payments must use the same
// format (selecto-payments, internal/shared/serviceauth).
const SignatureV2Header = "X-Service-Signature-V2"

func AddHeaders(req *http.Request, secret string, body []byte, requestID, correlationID string) {
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("X-Service-Name", "selecto-ecommerce")
	req.Header.Set("X-Service-Timestamp", timestamp)
	req.Header.Set(SignatureV2Header, "sha256="+SignatureV2(secret, req.Method, req.URL.RequestURI(), timestamp, body))
	req.Header.Set("X-Request-ID", requestID)
	req.Header.Set("X-Correlation-ID", correlationID)
}

// SignatureV2 is HMAC("v2\n" METHOD "\n" path?query "\n" timestamp "\n" body).
func SignatureV2(secret, method, requestURI, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v2\n" + strings.ToUpper(method) + "\n" + requestURI + "\n" + timestamp + "\n"))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
