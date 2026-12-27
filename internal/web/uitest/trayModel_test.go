package uitest

import "testing"

func TestTrayModel(t *testing.T) {
	unit(t, "trayModel_test.js")
	unit(t, "trayDownloads_test.js")
}
