package enginetest_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"drop/internal/signaling"
	"drop/internal/web/enginetest"
)

func TestLink(t *testing.T) {
	enginetest.Unit(t, "link_test.js")
}

// Logs the speed between two links of one page and the largest amount that the
// sender had buffered.
func TestLinkBuffer(t *testing.T) {
	const mebibytes = 200
	server := enginetest.NewServer(t)
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+blank)
	p.Timeout = 3 * time.Minute
	got := enginetest.Eval[struct {
		Largest  int     `json:"largest"`
		Speed    float64 `json:"speed"`
		Received int     `json:"received"`
		InOrder  bool    `json:"inOrder"`
	}](t, p, fmt.Sprintf(`import("%stest/linkPair.js").then(({measure}) => measure(%d))`, enginetest.AssetPath, mebibytes))
	t.Logf("%d MiB at %.1f MiB/s, at most %d bytes buffered", mebibytes, got.Speed, got.Largest)
	if got.Received != mebibytes*4 || !got.InOrder {
		t.Errorf("%d frames, in order: %v", got.Received, got.InOrder)
	}
	if limit := 2<<20 + 256<<10; got.Largest > limit {
		t.Errorf("%d bytes buffered, want at most %d", got.Largest, limit)
	}
}

// tabPair opens two tabs of one browser that are linked through the signaling
// server. In each, tab is the module linkTab.js.
func tabPair(t *testing.T) (b *enginetest.Browser, host, guest *enginetest.Page) {
	t.Helper()
	server := enginetest.NewServer(t)
	// No default server, so that the test needs no internet: this one answers
	// nobody.
	serveSignaling(t, server, signaling.ICEServer{URLs: []string{"stun:127.0.0.1:1024"}})
	serveAddress(server)
	b = enginetest.NewProfile(t).Start(t)
	open := func(code string) *enginetest.Page {
		p := b.Open(t, server.URL+blank)
		enginetest.Eval[any](t, p, fmt.Sprintf(`import("%stest/linkTab.js").then((tab) => {
			globalThis.tab = tab;
			return tab.start(%q);
		})`, enginetest.AssetPath, code))
		return p
	}
	// Only Chrome's own failure, described in linkPair.js, earns another try.
	for range 3 {
		host = open("")
		host.Wait(t, `tab.seen.code`)
		guest = open(enginetest.Eval[string](t, host, `tab.seen.code`))
		if waitOpen(t, host, guest) {
			return b, host, guest
		}
		host.Close()
		guest.Close()
	}
	t.Fatal("Chrome broke a connection 3 times")
	return nil, nil, nil
}

// waitOpen waits until the link is open in both tabs. It returns false when
// Chrome broke a connection. Any other end fails the test.
func waitOpen(t *testing.T, tabs ...*enginetest.Page) bool {
	t.Helper()
	type state struct {
		Open            bool     `json:"open"`
		Ends            []string `json:"ends"`
		BrowserFailures []string `json:"browserFailures"`
	}
	var states []state
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		states = states[:0]
		for _, p := range tabs {
			states = append(states, enginetest.Eval[state](t, p,
				`(({open, ends, browserFailures}) => ({open, ends, browserFailures}))(tab.seen)`))
		}
		if slices.ContainsFunc(states, func(s state) bool { return len(s.BrowserFailures) > 0 }) {
			t.Logf("Chrome broke a connection: %+v", states)
			return false
		}
		if slices.ContainsFunc(states, func(s state) bool { return len(s.Ends) > 0 }) {
			t.Fatalf("the link ended while it opened: %+v", states)
		}
		if !slices.ContainsFunc(states, func(s state) bool { return !s.Open }) {
			return true
		}
	}
	t.Fatalf("the link did not open: %+v", states)
	return false
}

func ends(t *testing.T, p *enginetest.Page) []string {
	t.Helper()
	p.Wait(t, `tab.seen.ends.length > 0`)
	return enginetest.Eval[[]string](t, p, `tab.seen.ends`)
}

func TestLinkTabs(t *testing.T) {
	const messages = 300
	_, host, guest := tabPair(t)
	for _, p := range []*enginetest.Page{host, guest} {
		enginetest.Eval[any](t, p, fmt.Sprintf(`void tab.sendMessages(%d)`, messages))
	}
	for name, p := range map[string]*enginetest.Page{"host": host, "guest": guest} {
		p.Wait(t, fmt.Sprintf(`tab.seen.control.length === %d && tab.seen.frames.length === %[1]d`, messages))
		if !enginetest.Eval[bool](t, p, `tab.seen.control.every((text, i) => text === String(i))`) {
			t.Errorf("%s: control messages out of order", name)
		}
		if !enginetest.Eval[bool](t, p, fmt.Sprintf(`tab.seen.frames.every(({size, first}, i) =>
			first === i %% 256 && size === (i === %d ? 262144 : i + 1))`, messages-1)) {
			t.Errorf("%s: frames out of order or cut", name)
		}
	}

	enginetest.Eval[any](t, guest, `tab.link.sendControl("bye"); tab.link.close()`)
	if got := ends(t, host); !slices.Equal(got, []string{"end", "lost"}) {
		t.Errorf("host ended with %q", got)
	}
	if last := enginetest.Eval[string](t, host, `tab.seen.control.at(-1)`); last != "bye" {
		t.Errorf("last message %q", last)
	}
	if got := ends(t, guest); !slices.Equal(got, []string{"closed"}) {
		t.Errorf("guest ended with %q", got)
	}
}

// The peer of a page that is reloaded learns of it at once, whether the page
// closes the link in pagehide, as the feed does, or says nothing.
func TestLinkReloadedTab(t *testing.T) {
	for name, prepare := range map[string]string{
		"silent": `undefined`,
		"closes": `addEventListener("pagehide", () => tab.link.close())`,
	} {
		t.Run(name, func(t *testing.T) {
			_, host, guest := tabPair(t)
			enginetest.Eval[any](t, guest, prepare)
			start := time.UnixMilli(int64(enginetest.Eval[float64](t, host, `Date.now()`)))
			guest.Reload(t)
			if got := ends(t, host); !slices.Equal(got, []string{"end", "lost"}) {
				t.Errorf("host ended with %q", got)
			}
			after := time.UnixMilli(int64(enginetest.Eval[float64](t, host, `tab.seen.endedAt`))).Sub(start)
			t.Logf("the link of the peer ended after %v", after)
			if after > 4*time.Second {
				t.Errorf("only by the limit of a lost connection")
			}
		})
	}
}

// A crashed tab leaves without a word, as a device that loses its network does.
func TestLinkCrashedTab(t *testing.T) {
	b, host, guest := tabPair(t)
	start := time.Now()
	ctx, cancel := context.WithTimeout(guest.Context(), time.Second)
	defer cancel()
	// A crashed tab never answers.
	_, _ = chromedp.Call(ctx, page.Crash, struct{}{})
	if got := ends(t, host); !slices.Equal(got, []string{"end", "lost"}) {
		t.Errorf("host ended with %q", got)
	}
	after := time.UnixMilli(int64(enginetest.Eval[float64](t, host, `tab.seen.endedAt`))).Sub(start)
	t.Logf("a crash ends the link of the peer after %v", after.Round(100*time.Millisecond))
	if after < 5*time.Second || after > 20*time.Second {
		t.Errorf("the link ended after %v", after)
	}
	if got := b.Problems(); !slices.Equal(got, []string{"page crashed"}) {
		t.Errorf("problems: %q", got)
	}
}
