package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestReceiver(t *testing.T) {
	enginetest.Unit(t, "receiver_test.js", "receiverDownloads_test.js", "receiverReturned_test.js")
}
