package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestWire(t *testing.T) {
	enginetest.Unit(t, "wire_test.js")
}
