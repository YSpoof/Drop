package uitest

import (
	"encoding/json/v2"
	"net/http"
	"testing"
	"time"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

// TestFormat runs format.js with the values that format.go is tested with, and
// with the words that the page hands to the scripts.
func TestFormat(t *testing.T) {
	server := enginetest.NewServer(t)
	server.Handle(uiPath, http.StripPrefix(uiPath, http.FileServer(http.Dir("../assets/ui"))))
	server.Handle("/format.json", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "../../text/testdata/format.json")
	}))
	server.Handle("/texts.json", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.MarshalWrite(w, text.ScriptTexts()); err != nil {
			t.Error(err)
		}
	}))

	page := enginetest.NewProfile(t).Start(t).Open(t, server.UnitURL("format_test.js"))
	page.Timeout = 2 * time.Minute
	for _, result := range page.Results(t) {
		t.Run(result.Name, func(t *testing.T) {
			if !result.Passed {
				t.Error(result.Error)
			}
		})
	}
}
