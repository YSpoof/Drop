package enginetest_test

import (
	"testing"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

func TestAlive(t *testing.T) {
	enginetest.Unit(t, "alive_test.js")
}

const aliveModule = `(await import("../test/alive_test.js"))`

// The events of a real page: resumed after a freeze, and closed by a reload.
func TestAlivePage(t *testing.T) {
	server := enginetest.NewServer(t)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+blank)
	enginetest.Eval[any](t, p, `(async () => `+aliveModule+`.watch())()`)
	for _, state := range []page.SetWebLifecycleStateState{
		page.SetWebLifecycleStateStateFrozen,
		page.SetWebLifecycleStateStateActive,
	} {
		_, err := chromedp.Call(p.Context(), page.SetWebLifecycleState,
			page.SetWebLifecycleStateParams{State: state})
		if err != nil {
			t.Fatal(err)
		}
	}
	p.Wait(t, `seen.includes("returned")`)
	p.Reload(t)
	if got := enginetest.Eval[string](t, p, `sessionStorage.getItem("closed") ?? ""`); got != "closed" {
		t.Errorf("the close function did not run at the reload: %q", got)
	}
}
