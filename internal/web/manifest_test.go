package web

import (
	"encoding/json/v2"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/yspoof/templstack/ui/uitest"

	"drop/internal/text"
)

func decodeManifest(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// Covers "Web manifest".
func TestManifest(t *testing.T) {
	client := uitest.New(t, New(Config{Manifest: true}))
	got := decodeManifest(t, []byte(client.Get("/manifest.json").Body))
	for name, want := range map[string]string{
		"name":             text.AppName,
		"short_name":       text.AppName,
		"description":      text.WebDescription,
		"lang":             "pt-BR",
		"display":          "standalone",
		"background_color": "#" + themes(t)["light"]["base-200"],
		"theme_color":      "#" + themes(t)["light"]["base-200"],
	} {
		if got[name] != want {
			t.Errorf("%s = %v, want %s", name, got[name], want)
		}
	}

	kinds := map[string]int{}
	for _, list := range []string{"icons", "screenshots"} {
		images, _ := got[list].([]any)
		for _, entry := range images {
			image := entry.(map[string]any)
			kind, _ := image["purpose"].(string)
			if list == "screenshots" {
				kind, _ = image["form_factor"].(string)
			}
			kinds[kind+" "+image["sizes"].(string)]++
			answer := client.Get(image["src"].(string))
			if answer.Status != http.StatusOK || answer.Header.Get("Content-Type") != image["type"] || !strings.Contains(answer.Header.Get("Cache-Control"), "immutable") {
				t.Errorf("%s: %d, %q", image["src"], answer.Status, answer.Header)
			}
		}
	}
	want := map[string]int{
		"any 192x192": 1, "any 512x512": 1, "maskable 192x192": 1, "maskable 512x512": 1,
		"narrow 720x1280": 1, "wide 1280x720": 1,
	}
	if !reflect.DeepEqual(kinds, want) {
		t.Errorf("images %v, want %v", kinds, want)
	}
}

// Covers "App from v1" of the requirement "Installed app of v1".
// testdata/v1/manifest.json is the manifest of v1. It has no id, and a browser
// then takes the start address.
func TestInstalledAppOfV1(t *testing.T) {
	file, err := os.ReadFile("testdata/v1/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	v1, v2 := decodeManifest(t, file), decodeManifest(t, manifest())
	if v2["id"] != v1["start_url"] {
		t.Errorf("id %v, want %v", v2["id"], v1["start_url"])
	}
	for _, name := range []string{"start_url", "share_target", "display", "name"} {
		if v1[name] == nil || !reflect.DeepEqual(v2[name], v1[name]) {
			t.Errorf("%s = %v, want %v", name, v2[name], v1[name])
		}
	}
}
