package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

const (
	policyStart = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self' "
	policyEnd   = "; worker-src 'self'; frame-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
)

func TestContentSecurityPolicy(t *testing.T) {
	tests := []struct {
		name, host, proto string
		analyticsID       string
		want              string
	}{
		{"local", "localhost:4321", "", "", policyStart + "ws://localhost:4321 https://api.ipify.org" + policyEnd},
		{"behind the tunnel", "drop.example", "https", "", policyStart + "wss://drop.example https://api.ipify.org" + policyEnd},
		{
			"analytics", "drop.example", "https", "G-TEST",
			"default-src 'none'; script-src 'self' https://www.googletagmanager.com; style-src 'self'; " +
				"img-src 'self' data: https://www.googletagmanager.com https://*.google-analytics.com; font-src 'self'; " +
				"connect-src 'self' wss://drop.example https://api.ipify.org https://www.googletagmanager.com https://*.google-analytics.com https://*.google.com" + policyEnd,
		},
		{"semicolon", "drop.example;script-src *", "https", "", policyStart + "https://api.ipify.org" + policyEnd},
		{"space", "drop.example *", "", "", policyStart + "https://api.ipify.org" + policyEnd},
		{"comma", "drop.example,script-src", "", "", policyStart + "https://api.ipify.org" + policyEnd},
		{"line break", "drop.example\r\nX-Injected: 1", "", "", policyStart + "https://api.ipify.org" + policyEnd},
		{"no host", "", "", "", policyStart + "https://api.ipify.org" + policyEnd},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = tt.host
			r.Header.Set("X-Forwarded-Proto", tt.proto)
			w := httptest.NewRecorder()
			Headers(Config{AnalyticsID: tt.analyticsID}, http.NotFoundHandler()).ServeHTTP(w, r)
			if got := w.Header().Values("Content-Security-Policy"); len(got) != 1 || got[0] != tt.want {
				t.Errorf("policy\n%q, want\n%q", got, tt.want)
			}
		})
	}
}

// The WebSocket needs the ResponseWriter of the server.
func TestHeadersPassTheResponseWriterOn(t *testing.T) {
	recorder := httptest.NewRecorder()
	Headers(Config{}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if w != http.ResponseWriter(recorder) {
			t.Errorf("next got a %T", w)
		}
	})).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
}
