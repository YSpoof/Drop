package main

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"drop/internal/build"
	"drop/internal/signaling"
)

const testTimeout = 10 * time.Second

func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// Covers "Default port" of the requirement "Listening address and shutdown".
func TestReadConfig(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want config
	}{
		{"nothing set", nil, config{port: "4321"}},
		{"empty values", map[string]string{"PORT": "", "DROP_ALLOWED_ORIGINS": "", "DROP_STUN_URLS": " , "}, config{port: "4321"}},
		{
			"everything set",
			map[string]string{
				"PORT":                  "8080",
				"DROP_CLIENT_IP_HEADER": "CF-Connecting-IP",
				"DROP_ALLOWED_ORIGINS":  " https://a.example, ,https://b.example,",
				"DROP_STUN_URLS":        "stun:a.example:3478, stun:b.example:3478",
			},
			config{
				port: "8080",
				signaling: signaling.ServerOptions{
					ClientIPHeader: "CF-Connecting-IP",
					AllowedOrigins: []string{"https://a.example", "https://b.example"},
				},
				iceServers: []signaling.ICEServer{{URLs: []string{"stun:a.example:3478", "stun:b.example:3478"}}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := readConfig(env(tt.env)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("readConfig = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Covers the requirement "Health endpoint".
func TestHealth(t *testing.T) {
	web := httptest.NewServer(routes(http.NotFoundHandler()))
	defer web.Close()
	request := func(t *testing.T, method, path string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, web.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, string(body)
	}
	healthy := func(t *testing.T, method, wantBody string) {
		t.Helper()
		resp, body := request(t, method, "/health")
		if resp.StatusCode != http.StatusOK || body != wantBody {
			t.Errorf("%s: %d %q, want 200 %q", method, resp.StatusCode, body, wantBody)
		}
		for name, want := range map[string]string{
			"Content-Type":  "application/json",
			"Cache-Control": "no-store",
		} {
			if got := resp.Header.Get(name); got != want {
				t.Errorf("%s: %s = %q, want %q", method, name, got, want)
			}
		}
	}

	t.Run("local build", func(t *testing.T) {
		healthy(t, http.MethodGet, `{"ok":true,"sha":"dev"}`)
		healthy(t, http.MethodHead, "")
	})
	t.Run("deployed build", func(t *testing.T) {
		defer func(version string) { build.Version = version }(build.Version)
		build.Version = "3372a14"
		healthy(t, http.MethodGet, `{"ok":true,"sha":"3372a14"}`)
	})
	t.Run("wrong method", func(t *testing.T) {
		resp, _ := request(t, http.MethodPost, "/health")
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, HEAD" {
			t.Errorf("POST: %d, Allow %q", resp.StatusCode, resp.Header.Get("Allow"))
		}
	})
	t.Run("other path", func(t *testing.T) {
		if resp, _ := request(t, http.MethodGet, "/"); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET /: %d, want 404", resp.StatusCode)
		}
	})
}

func TestRunReportsListenError(t *testing.T) {
	failure := errors.New("port in use")
	err := run(t.Context(), env(nil), func(string) (net.Listener, error) { return nil, failure }, io.Discard)
	if !errors.Is(err, failure) {
		t.Errorf("run = %v, want %v", err, failure)
	}
}

func TestListenAcceptsIPv4(t *testing.T) {
	ln, err := listen("0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatalf("IPv4 connection refused: %v", err)
	}
	conn.Close()
}
