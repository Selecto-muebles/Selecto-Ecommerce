package middleware

import "testing"

func TestRateLimitBucketGroupsIPv6ByPrefix(t *testing.T) {
	cases := map[string]string{
		"2001:db8:1:2:aaaa::1":  "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::99": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":       "2001:db8:1:3::/64",
		"192.0.2.7":             "192.0.2.7",
		"::ffff:192.0.2.7":      "192.0.2.7",
		"not-an-ip":             "not-an-ip",
	}
	for raw, want := range cases {
		if got := rateLimitBucketAddress(raw); got != want {
			t.Fatalf("rateLimitBucketAddress(%q) = %q, want %q", raw, got, want)
		}
	}
}
