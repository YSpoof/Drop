package text

import (
	"strings"
	"testing"
)

// The messages about refused objects name one of them and the buttons.
func TestDesktopFailures(t *testing.T) {
	texts := NewDesktopFailures()
	for _, words := range []string{texts.Refused.One, texts.Refused.Many} {
		for _, want := range []string{"{name}", ChooseFiles, ChooseFolder} {
			if !strings.Contains(words, want) {
				t.Errorf("%q has no %s", words, want)
			}
		}
	}
	if !strings.Contains(texts.Refused.Many, "{n}") {
		t.Errorf("%q has no number", texts.Refused.Many)
	}
	for _, reason := range []string{"busy", "gone", "folder", "state"} {
		if texts.Reasons[reason] == "" {
			t.Errorf("no words for the reason %s", reason)
		}
	}
	for command, words := range texts.Commands {
		if words == "" {
			t.Errorf("no words for the command %s", command)
		}
	}
}
