package enginetest_test

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/serviceworker"
	"github.com/chromedp/chromedp"

	"drop/internal/rtc"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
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

// contentCount is content of enginePage.js.
type contentCount struct {
	Arrived, HandedOver, Stored, MostInPage, MostInWorker, MostHeld int64
}

// wantStored checks that all content of one received file was stored, and
// that at no time more than the window was in memory: scenario "Large file" of
// "Received files on disk".
func wantStored(t *testing.T, got contentCount, size int64) {
	t.Helper()
	t.Logf("not stored yet, at most: %d bytes in the page, %d in the worker, %d together, window %d",
		got.MostInPage, got.MostInWorker, got.MostHeld, transfer.Window)
	if got.Arrived != size || got.HandedOver != size || got.Stored != size {
		t.Errorf("content %+v, want %d bytes", got, size)
	}
	if got.MostHeld == 0 || got.MostHeld > transfer.Window {
		t.Errorf("%d bytes were not stored, want at most %d", got.MostHeld, transfer.Window)
	}
}

// One text and one file in both directions at the same time.
func TestEndToEndTransfer(t *testing.T) {
	server, _, _ := feedServer(t)
	roles(t, func(t *testing.T, browserIsHost bool) {
		b := enginetest.NewProfile(t).Start(t)
		p := newEnginePair(t, b, server)
		p.connect(browserIsHost)
		// Both sent the same public address to the server.
		p.page.want(`tab.last("linkState").lan`, "true")
		waitEvent(p.peer, "a link in the same network", func(e rtc.LinkState) bool {
			return e.State == rtc.LinkConnected && e.LAN && e.PeerName == "Browser"
		})

		const browserText, goText = "from the browser: ação 🎉\n", "from the Go peer: ação 🎉\n"
		p.page.run(fmt.Sprintf(`tab.send("addText", {text: %q})`, browserText))
		if _, err := p.peer.engine.AddText(goText); err != nil {
			t.Fatal(err)
		}
		p.page.addGenerated("browser.bin", bigFile, browserSeed)
		own := p.peer.addGenerated("go.bin", bigFile, goSeed)
		p.page.Wait(t, `tab.offers("go.bin").every(Boolean)`)
		offer := p.peer.waitOffer("browser.bin")

		pulled := time.Now()
		p.peer.engine.Pull(offer.ID)
		p.page.run(`tab.send("pull", {ids: tab.offers("go.bin")})`)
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
		download := b.Download(t)
		if download.Name != "go.bin" {
			t.Errorf("the browser saved %q", download.Name)
		}
		wantContent(t, download.Path, bigFile, goSeed)
		wantStored(t, enginetest.Eval[contentCount](t, p.page.Page, `tab.content`), bigFile)

		items := p.wantAgreement()
		if got := states(items); len(items) != 4 || !slices.Equal(got, []string{"delivered", "done"}) {
			t.Errorf("%d items in the states %q: %+v", len(items), got, items)
		}
		for _, text := range []string{browserText, goText} {
			if !slices.ContainsFunc(slices.Collect(maps.Values(items)), func(item clientItem) bool { return item.Text == text }) {
				t.Errorf("no text %q in %+v", text, items)
			}
		}
	})
}

// Requirement "Intended end of a session", from each side and in each role. The
// file is still on its way, so its receiver keeps it as failed.
func TestEndToEndEnd(t *testing.T) {
	server, _, _ := feedServer(t)
	roles(t, func(t *testing.T, browserIsHost bool) {
		b := enginetest.NewProfile(t).Start(t)
		for name, browserEnds := range map[string]bool{"browser ends": true, "Go peer ends": false} {
			t.Run(name, func(t *testing.T) {
				p := newEnginePair(t, b, server)
				p.connect(browserIsHost)
				p.peer.addGenerated("go.bin", bigFile, goSeed)
				p.page.addGenerated("browser.bin", bigFile, browserSeed)
				offer := p.peer.waitOffer("browser.bin")
				p.page.Wait(t, `tab.offers("go.bin").every(Boolean)`)
				p.peer.engine.Pull(offer.ID)
				p.page.run(`tab.send("pull", {ids: tab.offers("go.bin")})`)
				p.peer.waitReceived(offer.ID, transfer.StateReceiving)
				p.page.Wait(t, `tab.last("receivedState", {state: "receiving"})`)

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
				items := p.wantAgreement()
				if got := states(items); len(items) != 2 || !slices.Equal(got, []string{"failed sessionEnded", "offered"}) {
					t.Errorf("%d items in the states %q: %+v", len(items), got, items)
				}
			})
		}
	})
}

// A service worker that sees every request of the page, as that of the web app.
const serviceWorker = `
self.oninstall = () => self.skipWaiting();
self.onactivate = (event) => event.waitUntil(self.clients.claim());
self.onfetch = () => {};
self.onmessage = ({source}) => source.postMessage("awake");`

// Scenario "Service worker stopped" of "Received files on disk".
func TestEndToEndServiceWorkerStopped(t *testing.T) {
	server, _, _ := feedServer(t)
	server.Handle("/worker.js", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, serviceWorker)
	}))
	b := enginetest.NewProfile(t).Start(t)
	p := newEnginePair(t, b, server)
	ctx := p.page.Context()
	stopped := make(chan struct{}, 100)
	err := chromedp.Listen(ctx, func(ev any) {
		updated, ok := ev.(*serviceworker.EventWorkerVersionUpdated)
		if !ok {
			return
		}
		for _, version := range updated.Versions {
			if version.RunningStatus == serviceworker.VersionRunningStatusStopped {
				select {
				case stopped <- struct{}{}:
				default:
				}
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chromedp.Call(ctx, serviceworker.Enable, cdp.Empty{}); err != nil {
		t.Fatal(err)
	}
	p.page.run(`await navigator.serviceWorker.register("/worker.js")`)
	p.page.Wait(t, `navigator.serviceWorker.controller`)
	p.connect(false)
	own := p.peer.addGenerated("go.bin", bigFile, goSeed)
	p.page.Wait(t, `tab.offers("go.bin").every(Boolean)`)
	p.page.run(`tab.send("pull", {ids: tab.offers("go.bin")})`)
	p.page.Wait(t, `tab.content.stored > 0`)

	// It can have stopped by itself before, so it is woken first.
	p.page.run(`
		const awake = Promise.withResolvers();
		navigator.serviceWorker.onmessage = awake.resolve;
		navigator.serviceWorker.startMessages();
		navigator.serviceWorker.controller.postMessage("wake up");
		await awake.promise;`)
	for len(stopped) > 0 {
		<-stopped
	}
	if _, err := chromedp.Call(ctx, serviceworker.StopAllWorkers, cdp.Empty{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(endToEndTimeout):
		t.Fatal("the service worker did not stop")
	}
	if at := enginetest.Eval[contentCount](t, p.page.Page, `tab.content`); at.Arrived == bigFile {
		t.Error("the file had arrived before the service worker stopped")
	}
	p.peer.waitOwn(own.ID, transfer.StateDelivered)
	wantContent(t, b.Download(t).Path, bigFile, goSeed)
	wantStored(t, enginetest.Eval[contentCount](t, p.page.Page, `tab.content`), bigFile)
	p.wantAgreement()
}
