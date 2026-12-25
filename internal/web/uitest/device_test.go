package uitest

import (
	"net/http"
	"testing"

	"drop/internal/text"
	"drop/internal/web/enginetest"
)

// TestDevice runs device.js with the default names that the page hands to it.
func TestDevice(t *testing.T) {
	server := enginetest.NewServer(t)
	server.Handle(uiPath, http.StripPrefix(uiPath, http.FileServer(http.Dir("../assets/ui"))))
	server.Handle("/texts.json", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(text.ShellTextsJSON()))
	}))
	page := enginetest.NewProfile(t).Start(t).Open(t, server.UnitURL("device_test.js"))
	for _, result := range page.Results(t) {
		t.Run(result.Name, func(t *testing.T) {
			if !result.Passed {
				t.Error(result.Error)
			}
		})
	}
}
