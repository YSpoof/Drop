package enginetest_test

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/transfer"
)

// bigFile is the size of the files that both sides send.
const bigFile = 100 << 20

// Seeds of the generated files.
const (
	browserSeed = 1
	goSeed      = 2
)

// roles runs a test with the browser as guest and as host.
func roles(t *testing.T, test func(t *testing.T, browserIsHost bool)) {
	t.Run("browser is guest", func(t *testing.T) { test(t, false) })
	t.Run("browser is host", func(t *testing.T) { test(t, true) })
}

// logSpeed logs how long the content took from its pull.
func logSpeed(t *testing.T, direction string, size int64, took time.Duration) {
	t.Helper()
	t.Logf("%s: %d MiB in %.1f s, %.1f MiB/s", direction, size>>20, took.Seconds(), float64(size>>20)/took.Seconds())
}

// One text and one file in both directions at the same time.
func TestEndToEndTransfer(t *testing.T) {
	server, _, _ := feedServer(t)
	roles(t, func(t *testing.T, browserIsHost bool) {
		testTransfer(t, newEnginePair(t, startChrome(t), server), browserIsHost)
	})
}

func testTransfer(t *testing.T, p *enginePair, browserIsHost bool) {
	p.connect(browserIsHost)
	// Both sent the same public address to the server.
	p.page.want(`tab.last("linkState").lan`, "true")
	waitEvent(p.peer, "a link in the same network", func(e rtc.LinkState) bool {
		return e.State == rtc.LinkConnected && e.LAN && e.PeerName == "Browser"
	})
	p.page.want(`tab.seen.filter(({type}) => type === "browserInfo")`, `[{"type":"browserInfo","missing":[]}]`)

	const browserText, goText = "from the browser: ação 🎉\n", "from the Go peer: ação 🎉\n"
	p.page.run(fmt.Sprintf(`tab.send("addText", {text: %q})`, browserText))
	if _, err := p.peer.engine.AddText(goText); err != nil {
		t.Fatal(err)
	}
	p.addInPage("browser.bin", bigFile, browserSeed)
	own := p.peer.addGenerated("go.bin", bigFile, goSeed)
	p.offered("go.bin")
	offer := p.peer.waitOffer("browser.bin")

	pulled := time.Now()
	p.peer.engine.Pull(offer.ID)
	p.pull("go.bin")
	_, receiving := p.peer.waitReceived(offer.ID, transfer.StateReceiving)
	sending := p.peer.waitOwn(own.ID, transfer.StateSending)
	done, received := p.peer.waitReceived(offer.ID, transfer.StateDone)
	delivered := p.peer.waitOwn(own.ID, transfer.StateDelivered)
	logSpeed(t, "browser to Go", bigFile, received.Sub(pulled))
	logSpeed(t, "Go to browser", bigFile, delivered.Sub(pulled))
	if receiving.After(delivered) || sending.After(received) {
		t.Error("the files were sent one after the other")
	}

	wantContent(t, filepath.Join(p.peer.dir, filepath.FromSlash(done.SavedAs)), bigFile, browserSeed)
	wantContent(t, p.wantSaved("go.bin completed")[0], bigFile, goSeed)
	p.page.want(`tab.content.arrived`, fmt.Sprint(bigFile))

	items := p.wantStates(4, "delivered", "done")
	for _, text := range []string{browserText, goText} {
		if !slices.ContainsFunc(slices.Collect(maps.Values(items)), func(item clientItem) bool { return item.Text == text }) {
			t.Errorf("no text %q in %+v", text, items)
		}
	}
}

// Requirement "Intended end of a session", from each side and in each role. The
// file is still on its way, so its receiver keeps it as failed.
func TestEndToEndEnd(t *testing.T) {
	server, _, _ := feedServer(t)
	roles(t, func(t *testing.T, browserIsHost bool) {
		b := startChrome(t)
		for name, browserEnds := range map[string]bool{"browser ends": true, "Go peer ends": false} {
			t.Run(name, func(t *testing.T) {
				p := newEnginePair(t, b, server)
				p.connect(browserIsHost)
				own := p.peer.addGenerated("go.bin", bigFile, goSeed)
				p.addInPage("browser.bin", bigFile, browserSeed)
				offer := p.peer.waitOffer("browser.bin")
				p.pull("go.bin")
				p.peer.engine.Pull(offer.ID)
				p.peer.waitReceived(offer.ID, transfer.StateReceiving)
				p.waitRunning("go.bin")

				if browserEnds {
					p.page.run(`tab.send("end")`)
				} else {
					p.peer.session.End()
				}
				p.peer.waitDone()
				ended, _ := waitEvent(p.peer, "the end of the session", func(rtc.SessionEnded) bool { return true })
				if want := (rtc.SessionEnded{Outcome: rtc.OutcomeEnded}); ended != want {
					t.Errorf("the session of the Go peer ended with %+v, want %+v", ended, want)
				}
				p.page.Wait(t, `tab.last("sessionEnded")`)
				p.page.want(`tab.last("sessionEnded")`, `{"type":"sessionEnded","outcome":"ended"}`)
				p.wantStates(2, "failed sessionEnded", "offered")
				p.wantSaved("go.bin cut")
				p.peer.wantOwnHistory(own, 0, "queued", "sending", "offered")
			})
		}
	})
}
