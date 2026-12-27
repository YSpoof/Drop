package web

import (
	"context"
	_ "embed"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/yspoof/templstack/ui"

	"drop/internal/web/assets"
)

// Config is what differs between the public server and the desktop app. The
// zero value is a page without analytics, service worker and manifest.
type Config struct {
	// Entry is the address of the script that starts the interface. Empty
	// stands for the entry of the web app in a browser.
	Entry string
	// Origin returns scheme and host for the share links of a request, or ""
	// when there is none. Nil stands for RequestOrigin.
	Origin func(*http.Request) string
	// Downloads names the client programs that this server offers.
	Downloads []string
	// AnalyticsID is the identifier of the Google Analytics property that counts
	// the visits. Headers then allows the hosts of the service. Without one, the
	// page measures nothing.
	AnalyticsID string
	// ServiceWorker says whether the page registers a service worker. The worker
	// that moves the visitors of v1 to v2 is served in any case.
	ServiceWorker bool
	// Manifest says whether the page can be installed as an app, which other apps
	// can share files to.
	Manifest bool
}

// New returns the handler of the web app: the page, its files, the QR code of a
// share link, robots.txt, the web manifest and the addresses of v1. It sets no
// security headers and answers any Host, so a caller wraps it with Headers or
// with checks of its own.
func New(cfg Config) http.Handler {
	if cfg.Origin == nil {
		cfg.Origin = RequestOrigin
	}
	tree := Handler()
	if cfg.ServiceWorker {
		tree = ServiceWorker(tree, ui.Worker{PublicFiles: workerFiles(), Source: serviceWorker})
	}
	page := withSite(cfg, ui.HostsFunc(tree, func(string) bool { return true }))

	mux := http.NewServeMux()
	mux.Handle("/{$}", page)
	mux.Handle("/_templstack/", page)
	mux.Handle("/", noStore(page)) // the error page
	mux.Handle(assets.Path, assets.Static)
	mux.Handle("GET /qr", noStore(qrCode(cfg.Origin)))
	if cfg.ServiceWorker {
		// The worker imports it. The browser keeps both, and asks for both again
		// when it looks for a new worker.
		mux.Handle("GET /worker/downloads.js", fixedFile("text/javascript; charset=utf-8", []byte(workerDownloads)))
	}
	// Only the service worker of a browser knows these addresses. A request that
	// passed it must save no file, and above all not the page.
	mux.Handle("/__download__/", noStore(http.NotFoundHandler()))
	mux.Handle("GET /robots.txt", fixedFile("text/plain; charset=utf-8", []byte(robots)))
	if cfg.Manifest {
		mux.Handle("GET /manifest.json", fixedFile("application/manifest+json", manifest()))
		mux.Handle("POST /web-share-catcher/", noStore(lostShare(lostShareTime)))
	}
	mux.Handle("GET /service-worker.js", fixedFile("text/javascript; charset=utf-8", []byte(leaveV1)))
	mux.Handle("GET /_app/version.json", noStore(versionForV1()))
	// A code of v1 names no session, so its query is dropped.
	home := noStore(http.RedirectHandler("/", http.StatusFound))
	mux.Handle("GET /share", home)
	mux.Handle("GET /share/{$}", home)
	return mux
}

var (
	//go:embed worker/serviceWorker.js
	serviceWorker string
	//go:embed worker/downloads.js
	workerDownloads string
	//go:embed worker/leaveV1.js
	leaveV1 string
)

// workerFiles returns the addresses of the files that the service worker keeps.
// Only messengers and app stores load the pictures it leaves out, and only the
// desktop app its scripts.
func workerFiles() []string {
	var addresses []string
	for _, name := range assets.Names() {
		if strings.HasPrefix(name, "ui/desktop") {
			continue
		}
		switch name {
		case "media/preview.webp", "media/screenshotNarrow.webp", "media/screenshotWide.webp":
		default:
			addresses = append(addresses, assets.Static.URL(name))
		}
	}
	return addresses
}

const (
	// maxLostShare is the largest request that Cloudflare lets through.
	maxLostShare  = 100 << 20
	lostShareTime = time.Minute
)

// lostShare answers a share that no service worker took. The page says that it
// failed, because it finds no files. Over HTTP/1.1 a browser reads the answer
// only after it has sent the files, so they are read and dropped, for at most
// limit.
func lostShare(limit time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// An error means that the connection is gone.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(limit))
		io.CopyN(io.Discard, r.Body, maxLostShare)
		http.Redirect(w, r, "/?shared=failed", http.StatusSeeOther)
	})
}

// robots lets search engines read everything.
const robots = "User-agent: *\nDisallow:\n"

// fixedFile answers with a file whose address holds no hash of its content.
func fixedFile(contentType string, body []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(body)
	})
}

// versionForV1 answers the question that an open page of v1 asks every 30 seconds:
// which version the site has. No build of v1 has this one, so the page offers to
// load the site again.
func versionForV1() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"version":"v2"}`)
	})
}

// noStore keeps the answers of next out of every cache. templstack leaves a
// Cache-Control that is already set.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// plainHost matches a host that can stand in a link and in a header. A name has
// at most 253 characters, and the port comes on top.
var plainHost = regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]{1,260}$`)

// RequestOrigin returns scheme and host of the address that the browser used,
// such as https://drop.example. It returns "" when the Host header holds a
// character that no address of a page has.
func RequestOrigin(r *http.Request) string {
	if !plainHost.MatchString(r.Host) {
		return ""
	}
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

// shareQuery follows the origin in a share link, and the code follows it.
const shareQuery = "/?c="

// site is what the layout needs from the configuration and the request.
type site struct {
	Config
	origin string
}

type siteKey struct{}

func withSite(cfg Config, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), siteKey{}, site{cfg, cfg.Origin(r)})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// siteOf returns the site of a request. Handler without New has the zero one.
func siteOf(ctx context.Context) site {
	s, _ := ctx.Value(siteKey{}).(site)
	return s
}

// shareLink returns the share link up to the code, or "" without an origin.
func (s site) shareLink() string {
	if s.origin == "" {
		return ""
	}
	return s.origin + shareQuery
}

func (s site) entry() string {
	if s.Entry == "" {
		return assets.Static.URL("ui/web.js")
	}
	return s.Entry
}
