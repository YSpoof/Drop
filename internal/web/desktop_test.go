package web

import (
	"strings"
	"testing"

	"github.com/yspoof/templstack/ui/uitest"

	"drop/internal/config"
	"drop/internal/text"
	"drop/internal/web/assets"
)

// The link of a server that refuses the app is the one that the app would send.
func TestAppLink(t *testing.T) {
	server, err := config.ParseServer(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	for _, goos := range []string{"linux", "windows"} {
		d := Desktop{Window: "app", Platform: goos, SiteOrigin: server.Origin()}
		if got, want := appLink(d), server.AppDownloadLink(goos); got != want {
			t.Errorf("%s: %q, want %q", goos, got, want)
		}
		d.UpdateLink = "https://drop.example/new"
		if got := appLink(d); got != d.UpdateLink {
			t.Errorf("%s: %q, want the link of the app", goos, got)
		}
	}
	if got := appLink(Desktop{}); got != "" {
		t.Errorf("the public page has the link %q", got)
	}
}

func TestGone(t *testing.T) {
	for _, tt := range []struct {
		away, window, title, hint string
	}{
		{"", "app", "", ""},
		{"connectionLost", "tab", "", ""},
		{"detached", "tab", text.OpenElsewhere, text.OpenElsewhereHint},
		{"quitting", "tab", text.AppEnded, text.AppEndedTab},
		{"appEnded", "app", text.AppEnded, text.AppEndedWindow},
		{"appEnded", "", text.AppEnded, text.AppEndedTab},
	} {
		d := Desktop{Away: tt.away, Window: tt.window}
		if title, hint := goneTitle(d), goneHint(d); title != tt.title || hint != tt.hint || isGone(d) != (title != "") {
			t.Errorf("%+v: %q, %q", d, title, hint)
		}
	}
}

// The configuration of the desktop app: the entry of its own, and the parts of the
// web app that need the public site left out.
func TestDesktopEntry(t *testing.T) {
	entry := assets.Static.URL("ui/desktop.js")
	client := uitest.New(t, New(Config{Entry: entry}))
	page := client.Get("/").Body
	if !strings.Contains(page, `src="`+entry+`"`) {
		t.Error("the page does not load the entry")
	}
	for _, unwanted := range []string{"ui/web.js", "manifest", "data-analytics", "data-templstack-worker"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("the page names %s", unwanted)
		}
	}
}
