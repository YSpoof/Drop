package window

import "testing"

// The values are those that a task manager showed for the window of Drop, on
// Wayland with a browser that ignores --class.
func TestIdentifier(t *testing.T) {
	for kind, want := range map[Kind]string{
		Chrome:   "chrome-_text_html,Drop-Default",
		Chromium: "chrome-_text_html,Drop-Default",
		Edge:     "msedge-_text_html,Drop-Default",
	} {
		if got := Identifier(kind); got != want {
			t.Errorf("Identifier(%s) = %q, want %q", kind, got, want)
		}
	}
}
