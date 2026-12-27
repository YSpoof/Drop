package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"drop/internal/desktop/window"
	"drop/internal/text"
)

// The user adds the app to the applications menu, clicks the same place again and
// removes the entry with the button for that: "Added" of the entry in the
// applications menu. A failure is told.
func TestEndToEndMenuEntry(t *testing.T) {
	ua := newUserApp(t)
	ua.firstStart()
	ua.menu(text.MenuSettings)
	add, remove := button("#menuEntry", text.AddToMenu), button("#menuEntry", text.RemoveFromMenu)
	data := filepath.Dir(ua.options.DataDir)
	wantFiles := func(when string, want bool) {
		t.Helper()
		for _, name := range []string{entryName, iconName} {
			if _, err := os.Stat(filepath.Join(data, name)); (err == nil) != want {
				t.Errorf("%s: %s: %v, want it to exist: %v", when, name, err, want)
			}
		}
	}

	added := element("#menuEntryAdded")
	shown := added + "?.checkVisibility({visibilityProperty: true})"

	wantFiles("at first", false)
	ua.until("!" + shown)
	ua.tap(add)
	place := ua.centerOf(element("#menuEntry button"))
	ua.reads(remove, text.RemoveFromMenu)
	wantFiles("added", true)
	ua.reads(added, text.MenuEntryAdded)
	class := window.Identifier(ua.options.browsers()[0].Kind)
	if got := read(t, filepath.Join(data, entryName)); !strings.Contains(got, "\nStartupWMClass="+class+"\n") {
		t.Errorf("entry =\n%s", got)
	}

	ua.clickAt(place)
	// The app does this after what the click before asked for.
	ua.tap(button("#settingsSheet", text.OpenDownloads))
	ua.wantOpened(ua.downloads())
	wantFiles("after another click on the same place", true)

	ua.tap(remove)
	ua.until("!(" + remove + ")")
	ua.until("!" + shown)
	wantFiles("removed", false)

	if err := os.Remove(filepath.Join(data, "applications")); err != nil {
		t.Fatal(err)
	}
	addContent(t, filepath.Join(data, "applications"), 1) // a file where the folder goes
	ua.tap(add)
	ua.reads(element("#toasts"), text.NewDesktopFailures().Commands["setMenuEntry"])
	ua.until("!(" + remove + ")")
	ua.closeSheet()
	ua.close()
}

// centerOf returns where the middle of an element is.
func (p *windowPage) centerOf(find string) map[string]any {
	p.Helper()
	place, _ := p.eval(`(({x, y, width, height}) => ({x: x + width / 2, y: y + height / 2}))(` +
		find + `.getBoundingClientRect())`).(map[string]any)
	return place
}

// clickAt clicks a place, whatever is there.
func (p *windowPage) clickAt(place map[string]any) {
	p.Helper()
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		p.call("Input.dispatchMouseEvent", map[string]any{
			"type": kind, "x": place["x"], "y": place["y"], "button": "left", "clickCount": 1,
		})
	}
}
