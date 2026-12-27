package enginetest

import (
	"os"
	"strings"
	"testing"
)

// TestUnitInFirefox runs the unit pages of the other tests in the Firefox of
// $DROP_FIREFOX. The tests around them that need more than a page stay with
// Chrome.
func TestUnitInFirefox(t *testing.T) {
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" {
		t.Skip("set DROP_FIREFOX to a Firefox binary to run the unit pages in it")
	}
	// Grouped as the tests that call Unit.
	for _, modules := range [][]string{
		{"alive_test.js"},
		{"batch_test.js"},
		{"crc32_test.js"},
		{"download_test.js", "downloadWorker_test.js"},
		{"engine_test.js"},
		{"feed_test.js", "feedAttach_test.js", "feedFiles_test.js"},
		{"link_test.js"},
		{"names_test.js"},
		{"pick_test.js"},
		{"rate_test.js"},
		{"receiver_test.js", "receiverDownloads_test.js", "receiverReturned_test.js"},
		{"save_test.js"},
		{"sender_test.js"},
		{"session_test.js", "sessionServer_test.js", "sessionPage_test.js"},
		{"store_test.js"},
		{"storeFaults_test.js"},
		{"assert_test.js"},
		{"wire_test.js"},
		{"zip_test.js"},
		{"zipStream_test.js"},
	} {
		t.Run(strings.TrimSuffix(modules[0], "_test.js"), func(t *testing.T) {
			server := NewServer(t)
			f := StartFirefox(t, binary)
			f.Timeout = unitTimeout
			f.Open(t, server.UnitURL(modules...))
			for _, result := range EvalFirefox[[]Result](t, f, "unitDone") {
				t.Run(result.Name, func(t *testing.T) {
					if !result.Passed {
						t.Error(result.Error)
					}
				})
			}
		})
	}
}
