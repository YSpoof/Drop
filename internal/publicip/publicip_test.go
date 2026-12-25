package publicip

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

func TestLookup(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"address", http.StatusOK, "203.0.113.7", "203.0.113.7"},
		{"address with a line end", http.StatusOK, "203.0.113.7\n", "203.0.113.7"},
		{"IPv6 address", http.StatusOK, "2001:db8::1", ""},
		{"other text", http.StatusOK, "<html>blocked</html>", ""},
		{"empty answer", http.StatusOK, "", ""},
		{"error status", http.StatusServiceUnavailable, "203.0.113.7", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				w.Write([]byte(test.body))
			}))
			defer service.Close()
			if got := Lookup(t.Context(), service.URL); got != test.want {
				t.Errorf("Lookup = %q, want %q", got, test.want)
			}
		})
	}
}

func TestLookupServiceUnreachable(t *testing.T) {
	service := httptest.NewServer(http.NotFoundHandler())
	url := service.URL
	service.Close()
	if got := Lookup(t.Context(), url); got != "" {
		t.Errorf("Lookup = %q, want none", got)
	}
}

func TestLookupContextEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := Lookup(ctx, "http://127.0.0.1:1"); got != "" {
		t.Errorf("Lookup = %q, want none", got)
	}
}

// TestLookupServiceSilent is the scenario "Service silent": the lookup gives up
// after 3 seconds.
func TestLookupServiceSilent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		// A transport that never answers stands in for the silent service.
		previous := http.DefaultClient.Transport
		http.DefaultClient.Transport = silent{}
		defer func() { http.DefaultClient.Transport = previous }()
		if got := Lookup(t.Context(), "http://service.invalid"); got != "" {
			t.Errorf("Lookup = %q, want none", got)
		}
		if waited := time.Since(start); waited != limit {
			t.Errorf("waited %v, want %v", waited, limit)
		}
	})
}

type silent struct{}

func (silent) RoundTrip(request *http.Request) (*http.Response, error) {
	<-request.Context().Done()
	return nil, request.Context().Err()
}
