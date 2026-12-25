// Package uitest runs the unit pages of the pure interface modules in
// internal/web/assets/ui.
package uitest

import (
	"net/http"
	"testing"
	"time"

	"drop/internal/web/enginetest"
)

const uiPath = enginetest.AssetPath + "ui/"

// unit runs a test module of testdata like enginetest.Unit, on a server that
// also has the interface modules, as "../ui/name.js".
func unit(t *testing.T, module string) {
	t.Helper()
	server := enginetest.NewServer(t)
	server.Handle(uiPath, http.StripPrefix(uiPath, http.FileServer(http.Dir("../assets/ui"))))
	page := enginetest.NewProfile(t).Start(t).Open(t, server.UnitURL(module))
	page.Timeout = 2 * time.Minute
	for _, result := range page.Results(t) {
		t.Run(result.Name, func(t *testing.T) {
			if !result.Passed {
				t.Error(result.Error)
			}
		})
	}
}

func TestSessionState(t *testing.T) {
	unit(t, "sessionState_test.js")
}
