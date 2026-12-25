package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestRate(t *testing.T) {
	enginetest.Unit(t, "rate_test.js")
}
