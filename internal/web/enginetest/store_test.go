package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestStore(t *testing.T) {
	enginetest.Unit(t, "store_test.js")
}

func TestStoreFaults(t *testing.T) {
	enginetest.Unit(t, "storeFaults_test.js")
}
