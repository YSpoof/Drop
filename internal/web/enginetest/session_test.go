package enginetest_test

import (
	"testing"

	"drop/internal/web/enginetest"
)

func TestSession(t *testing.T) {
	enginetest.Unit(t, "session_test.js", "sessionServer_test.js", "sessionPage_test.js")
}
