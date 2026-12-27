package uitest

import (
	"io"
	"net/http"
	"testing"
	"time"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

// TestRowTexts runs rowTexts.js with the words that the page hands to the trays.
func TestRowTexts(t *testing.T) {
	server := enginetest.NewServer(t)
	server.Handle(uiPath, http.StripPrefix(uiPath, http.FileServer(http.Dir("../assets/ui"))))
	server.Handle("/texts.json", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, text.TrayTextsJSON()); err != nil {
			t.Error(err)
		}
	}))

	page := enginetest.NewProfile(t).Start(t).Open(t, server.UnitURL("rowTexts_test.js"))
	page.Timeout = 2 * time.Minute
	for _, result := range page.Results(t) {
		t.Run(result.Name, func(t *testing.T) {
			if !result.Passed {
				t.Error(result.Error)
			}
		})
	}
}
