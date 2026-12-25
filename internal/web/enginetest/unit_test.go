package enginetest_test

import (
	"strings"
	"testing"

	"drop/internal/web/enginetest"
)

func TestAssert(t *testing.T) {
	enginetest.Unit(t, "assert_test.js")
}

// The page must report what a test module cannot: a passing, a failing and a
// hanging test, and a module that does not load.
func TestUnit(t *testing.T) {
	enginetest.NewServer(t)
	out, err := inner(t, "TestInnerUnit")
	if err == nil {
		t.Error("the inner test passed")
	}
	for _, want := range []string{
		"--- PASS: TestInnerUnit/outcomes_test.js/passes ",
		"--- FAIL: TestInnerUnit/outcomes_test.js/fails ",
		`Error: got {"sum":3}, want {"sum":4}`,
		"outcomes_test.js:8", // the stack
		"--- FAIL: TestInnerUnit/outcomes_test.js/hangs ",
		"timed out after 200 ms",
		"--- FAIL: TestInnerUnit/absent_test.js ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in the output", want)
		}
	}
	if got := strings.Count(out, "--- PASS: TestInnerUnit/") + strings.Count(out, "--- FAIL: TestInnerUnit/"); got != 4 {
		t.Errorf("%d subtests, want 4", got)
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestInnerUnit(t *testing.T) {
	onlyInner(t)
	enginetest.Unit(t, "outcomes_test.js", "absent_test.js")
}

func TestUnitPageShowsResults(t *testing.T) {
	server := enginetest.NewServer(t)
	b := enginetest.NewProfile(t).Start(t)
	p := b.Open(t, server.UnitURL("outcomes_test.js"))
	if got := len(p.Results(t)); got != 3 {
		t.Fatalf("%d results", got)
	}
	shown := enginetest.Eval[string](t, p, "document.body.innerText")
	for _, want := range []string{"1 passed, 2 failed", "✓ outcomes_test.js/passes", "✗ outcomes_test.js/hangs"} {
		if !strings.Contains(shown, want) {
			t.Errorf("no %q on the page:\n%s", want, shown)
		}
	}
}
