package web

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func askQR(host, proto, query string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/qr"+query, nil)
	r.Host = host
	r.Header.Set("X-Forwarded-Proto", proto)
	w := httptest.NewRecorder()
	New(Config{}).ServeHTTP(w, r)
	return w
}

// Covers "Scan", "Behind the tunnel" and "Local server", for each length of
// address that is in use. The link that the page copies is the same.
func TestScan(t *testing.T) {
	long := strings.Repeat("a", 52) + ".example"
	if len(long) != 60 {
		t.Fatal(len(long))
	}
	tests := []struct{ name, host, proto, want string }{
		{"local server", "localhost:4321", "", "http://localhost:4321/?c=4821"},
		{"production", "drop.lzart.com.br", "https", "https://drop.lzart.com.br/?c=4821"},
		{"60 characters", long, "https", "https://" + long + "/?c=4821"},
		{"other scheme", "drop.example", "ftp", "http://drop.example/?c=4821"},
		{"IPv6", "[::1]:4321", "", "http://[::1]:4321/?c=4821"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := askQR(tt.host, tt.proto, "?c=4821")
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/svg+xml" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%d, %v", w.Code, w.Header())
			}
			if got := decodeQR(t, readSVG(t, w.Body.Bytes())); got != tt.want {
				t.Errorf("the QR code holds %q, want %q", got, tt.want)
			}

			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = tt.host
			r.Header.Set("X-Forwarded-Proto", tt.proto)
			page := httptest.NewRecorder()
			New(Config{}).ServeHTTP(page, r)
			if link := `data-share-link="` + strings.TrimSuffix(tt.want, "4821") + `"`; !strings.Contains(page.Body.String(), link) {
				t.Errorf("the page has no %s", link)
			}
		})
	}
}

// The desktop app gives the origin of the public site.
func TestConfiguredOrigin(t *testing.T) {
	h := New(Config{Origin: func(*http.Request) string { return "https://drop.example" }})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:5000/qr?c=0007", nil))
	if got := decodeQR(t, readSVG(t, w.Body.Bytes())); got != "https://drop.example/?c=0007" {
		t.Errorf("the QR code holds %q", got)
	}
}

func TestNotACode(t *testing.T) {
	for _, query := range []string{"", "?c=", "?c=482", "?c=48211", "?c=48a1", "?c=+482", "?c=%D9%A4821", "?c=4821%0A", "?c=https://other.example", "?code=4821"} {
		w := askQR("drop.example", "https", query)
		if w.Code != http.StatusBadRequest || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "<svg") {
			t.Errorf("%s: %d, %q, %q", query, w.Code, w.Header().Get("Cache-Control"), w.Body)
		}
	}
}

// A host that is no address reaches neither a QR code nor a link of the page.
func TestHostThatIsNoAddress(t *testing.T) {
	for _, host := range []string{"drop.example;x", `drop.example"><script>`, "user@drop.example", "drop.example/path", "drop example", strings.Repeat("a", 261)} {
		if w := askQR(host, "https", "?c=4821"); w.Code != http.StatusBadRequest {
			t.Errorf("%s: QR code with status %d", host, w.Code)
		}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = host
		page := httptest.NewRecorder()
		New(Config{}).ServeHTTP(page, r)
		if body := page.Body.String(); page.Code != http.StatusOK || !strings.Contains(body, `data-share-link=""`) || strings.Contains(body, "og:image") {
			t.Errorf("%s: status %d, or a page with a link", host, page.Code)
		}
	}
}

var pathRun = regexp.MustCompile(`M(\d+) (\d+)h(\d+)v1h-(\d+)z`)

// readSVG returns the dark modules of a QR code, by row and column. It checks the
// white background and the margin of 4 modules.
func readSVG(t *testing.T, svg []byte) [][]bool {
	t.Helper()
	var image struct {
		ViewBox string `xml:"viewBox,attr"`
		Rects   []struct {
			Width  int    `xml:"width,attr"`
			Height int    `xml:"height,attr"`
			Fill   string `xml:"fill,attr"`
		} `xml:"rect"`
		Paths []struct {
			D    string `xml:"d,attr"`
			Fill string `xml:"fill,attr"`
		} `xml:"path"`
	}
	if err := xml.Unmarshal(svg, &image); err != nil {
		t.Fatal(err)
	}
	if len(image.Rects) != 1 || len(image.Paths) != 1 || image.Rects[0].Fill != "#fff" || image.Paths[0].Fill != "" {
		t.Fatalf("want black modules in one path on one white area: %.200s", svg)
	}
	full := image.Rects[0].Width
	if side := strconv.Itoa(full); image.Rects[0].Height != full || image.ViewBox != "0 0 "+side+" "+side {
		t.Fatalf("the background does not fill the image: %.200s", svg)
	}
	if rest := pathRun.ReplaceAllString(image.Paths[0].D, ""); rest != "" {
		t.Fatalf("unknown path command: %s", rest)
	}
	size := full - 2*4
	modules := make([][]bool, size)
	for y := range modules {
		modules[y] = make([]bool, size)
	}
	for _, run := range pathRun.FindAllStringSubmatch(image.Paths[0].D, -1) {
		var n [4]int
		for i := range n {
			n[i], _ = strconv.Atoi(run[i+1])
		}
		x, y, length := n[0]-4, n[1]-4, n[2]
		if x < 0 || y < 0 || x+length > size || y >= size || n[3] != length {
			t.Fatalf("run %s lies in the margin", run[0])
		}
		for i := range length {
			modules[y][x+i] = true
		}
	}
	return modules
}
