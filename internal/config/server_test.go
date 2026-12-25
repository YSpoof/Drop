package config

import (
	"strings"
	"testing"

	"drop/internal/build"
)

func parse(address string) (Server, error) {
	return ParseServer(func(name string) string {
		if name == "DROP_WS_URL" {
			return address
		}
		return ""
	})
}

func TestSignalingServerAddress(t *testing.T) {
	for _, test := range []struct{ name, variable, want string }{
		{"unset", "", "wss://drop.lzart.com.br/ws"},
		{"variable set", "ws://127.0.0.1:4321/ws", "ws://127.0.0.1:4321/ws"},
		{"other server", "wss://drop.example/signal?x=1", "wss://drop.example/signal?x=1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, err := parse(test.variable)
			if err != nil || s.URL != test.want {
				t.Fatalf("URL = %q, %v", s.URL, err)
			}
		})
	}
}

func TestInvalidSignalingServerAddress(t *testing.T) {
	for _, address := range []string{
		"drop.example",
		"drop.example:4321",
		"https://drop.example/ws",
		"ws:///ws",
		"ws://:4321/ws",
		"ws:drop.example",
		"ws://drop.example:port/ws",
		"://",
		" ",
	} {
		if s, err := parse(address); err == nil || !strings.Contains(err.Error(), "DROP_WS_URL") {
			t.Errorf("%q: %+v, %v", address, s, err)
		}
	}
}

func TestShareLink(t *testing.T) {
	for _, test := range []struct{ address, code, want string }{
		{"", "4821", "https://drop.lzart.com.br/?c=4821"},
		{"ws://127.0.0.1:4321/ws", "0042", "http://127.0.0.1:4321/?c=0042"},
		{"wss://drop.example:443/ws", "4821", "https://drop.example/?c=4821"},
		{"ws://drop.example:80/ws", "4821", "http://drop.example/?c=4821"},
		{"wss://drop.example:80/ws", "4821", "https://drop.example:80/?c=4821"},
		{"ws://drop.example:443/ws", "4821", "http://drop.example:443/?c=4821"},
		{"ws://drop.example:/ws", "4821", "http://drop.example/?c=4821"},
		{"ws://192.168.0.10:4321/ws", "4821", "http://192.168.0.10:4321/?c=4821"},
		{"ws://[::1]:4321/ws", "4821", "http://[::1]:4321/?c=4821"},
		{"wss://[::1]:443/ws", "4821", "https://[::1]/?c=4821"},
		{"wss://[fe80::443]/ws", "4821", "https://[fe80::443]/?c=4821"},
		{"wss://user:secret@drop.example/ws?x=1", "4821", "https://drop.example/?c=4821"},
		{"WSS://drop.example/ws", "4821", "https://drop.example/?c=4821"},
	} {
		s, err := parse(test.address)
		if err != nil {
			t.Errorf("%q: %v", test.address, err)
			continue
		}
		if got := s.ShareLink(test.code); got != test.want {
			t.Errorf("%q: ShareLink = %q, want %q", test.address, got, test.want)
		}
	}
}

func TestOrigin(t *testing.T) {
	for address, want := range map[string]string{
		"":                                 "https://drop.lzart.com.br",
		"ws://127.0.0.1:4321/ws":           "http://127.0.0.1:4321",
		"wss://drop.example:443/ws?c=4821": "https://drop.example",
	} {
		s, err := parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Origin(); got != want {
			t.Errorf("%q: Origin = %q, want %q", address, got, want)
		}
	}
}

func TestDownloadLink(t *testing.T) {
	for _, test := range []struct{ address, goos, want string }{
		{"", "linux", "https://drop.lzart.com.br/downloads/Drop-cli-linux_x64"},
		{"", "windows", "https://drop.lzart.com.br/downloads/Drop-cli-win_x64.exe"},
		{"ws://127.0.0.1:4321/ws", "linux", "http://127.0.0.1:4321/downloads/Drop-cli-linux_x64"},
	} {
		s, err := parse(test.address)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.DownloadLink(test.goos); got != test.want {
			t.Errorf("DownloadLink(%q) = %q, want %q", test.goos, got, test.want)
		}
	}
}

func TestUpdateNotice(t *testing.T) {
	for _, test := range []struct {
		name      string
		announced int
		want      bool
	}{
		{"newer release", build.ClientVersion + 1, true},
		{"same release, other build", build.ClientVersion, false},
		{"older server", build.ClientVersion - 1, false},
		{"not announced", 0, false},
	} {
		if got := UpdateAvailable(test.announced); got != test.want {
			t.Errorf("%s: UpdateAvailable(%d) = %t", test.name, test.announced, got)
		}
	}
}
