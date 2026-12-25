package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestNames(t *testing.T) {
	enginetest.Unit(t, "names_test.js")
}
