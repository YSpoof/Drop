package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestBatch(t *testing.T) {
	enginetest.Unit(t, "batch_test.js")
}
