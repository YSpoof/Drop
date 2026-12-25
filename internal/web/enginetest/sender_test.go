package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestSender(t *testing.T) {
	enginetest.Unit(t, "sender_test.js")
}
