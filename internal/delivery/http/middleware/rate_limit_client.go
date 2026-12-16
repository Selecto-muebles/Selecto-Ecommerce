package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/netip"

	"github.com/gin-gonic/gin"
)

const rateLimitClientKey = "rate_limit_client"

// RateLimitClient accepts an address only when our load balancer overwrites
// both headers with its private token and the observed client IP. Forwarded
// headers supplied by the browser alone must never create a new quota.
func RateLimitClient(edgeSecret string) gin.HandlerFunc {
	expected := sha256.Sum256([]byte(edgeSecret))
	return func(c *gin.Context) {
		token := c.GetHeader("X-Selecto-Edge-Token")
		address := c.GetHeader("X-Selecto-Client-IP")
		c.Request.Header.Del("X-Selecto-Edge-Token")
		c.Request.Header.Del("X-Selecto-Client-IP")
		provided := sha256.Sum256([]byte(token))
		if len(edgeSecret) >= 32 && subtle.ConstantTimeCompare(expected[:], provided[:]) == 1 {
			if ip, err := netip.ParseAddr(address); err == nil && ip.Zone() == "" {
				c.Set(rateLimitClientKey, ip.Unmap().String())
			}
		}
		c.Next()
	}
}

// ClientNetwork is the client identity used by the rate limits: the verified
// edge address or the peer address, with IPv6 grouped by /64.
func ClientNetwork(c *gin.Context) string {
	return rateLimitClient(c)
}

// ClientAddress is the exact client IP, only when the edge verified it.
func ClientAddress(c *gin.Context) string {
	if address, ok := c.Get(rateLimitClientKey); ok {
		return address.(string)
	}
	return ""
}

func rateLimitClient(c *gin.Context) string {
	if address, ok := c.Get(rateLimitClientKey); ok {
		return "edge:" + rateLimitBucketAddress(address.(string))
	}
	// Prefixes prevent direct gateway traffic from spending a verified client's
	// quota, even when a gateway address coincides with a visitor's address.
	return "peer:" + rateLimitBucketAddress(c.ClientIP())
}

// rateLimitBucketAddress groups IPv6 clients by their /64: a single subscriber
// usually owns a whole /64 and could otherwise rotate addresses for a new quota.
func rateLimitBucketAddress(raw string) string {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return raw
	}
	ip = ip.Unmap()
	if ip.Is4() {
		return ip.String()
	}
	prefix, err := ip.WithZone("").Prefix(64)
	if err != nil {
		return ip.String()
	}
	return prefix.String()
}
