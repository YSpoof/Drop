package web

import (
	"net/http"
	"strings"
)

// Headers adds the security headers of the public server to every answer of
// next. cfg is the configuration of the page. next gets the ResponseWriter
// itself, because a WebSocket takes over the connection.
func Headers(cfg Config, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		header.Set("Content-Security-Policy", policy(cfg.AnalyticsID != "", RequestOrigin(r)))
		next.ServeHTTP(w, r)
	})
}

// policy returns the Content Security Policy for a page at origin. The frames are
// those that open a download of the service worker. Saving a file from memory and
// WebRTC need no entry.
func policy(analytics bool, origin string) string {
	scripts, images, connections := "'self'", "'self' data:", "'self'"
	if origin != "" {
		// Older versions of Safari do not count the WebSocket as 'self'.
		connections += " ws" + strings.TrimPrefix(origin, "http")
	}
	connections += " https://api.ipify.org"
	if analytics {
		// The hosts that Google lists for Analytics without advertising.
		scripts += " https://www.googletagmanager.com"
		images += " https://www.googletagmanager.com https://*.google-analytics.com"
		connections += " https://www.googletagmanager.com https://*.google-analytics.com https://*.google.com"
	}
	return strings.Join([]string{
		"default-src 'none'",
		"script-src " + scripts,
		"style-src 'self'",
		"img-src " + images,
		"font-src 'self'",
		"connect-src " + connections,
		"worker-src 'self'",
		"frame-src 'self'",
		"manifest-src 'self'",
		"base-uri 'none'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}
