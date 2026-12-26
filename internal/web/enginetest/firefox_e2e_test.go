package enginetest_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// foxTab is feedTab in Firefox.
type foxTab struct {
	*enginetest.Firefox
	t *testing.T
}

func (p foxTab) run(statements string) {
	p.t.Helper()
	enginetest.EvalFirefox[any](p.t, p.Firefox, "(async () => {"+statements+"})()")
}

func (p foxTab) want(expression, want string) {
	p.t.Helper()
	got := enginetest.EvalFirefox[string](p.t, p.Firefox, "String(JSON.stringify("+expression+"))")
	if got != want {
		p.t.Errorf("%s is %s, want %s", expression, got, want)
	}
}

// pageProbe runs in the page as its own script. It keeps the errors of the page,
// which Firefox does not collect, and the connection of the link, whose frame
// size the page does not show.
const pageProbe = `
import {frameSize} from "../js/wire.js";
const problems = [];
addEventListener("error", ({message}) => problems.push(message));
addEventListener("unhandledrejection", ({reason}) => problems.push(String(reason)));
let connection;
const setRemoteDescription = RTCPeerConnection.prototype.setRemoteDescription;
RTCPeerConnection.prototype.setRemoteDescription = function (...of) {
	connection = this;
	return setRemoteDescription.apply(this, of);
};
globalThis.probe = {
	problems,
	sizes: () => {
		const {maxMessageSize} = connection.sctp;
		return {maxMessageSize, frameSize: frameSize(maxMessageSize)};
	},
};`

// foxPair is enginePair with Firefox as the browser client.
type foxPair struct {
	t    *testing.T
	page foxTab
	peer *goPeer
}

// newFoxPair is newEnginePair for Firefox.
func newFoxPair(t *testing.T, binary string, server *enginetest.Server) foxPair {
	t.Helper()
	peer := newGoPeer(t, server, t.TempDir())
	f := enginetest.StartFirefox(t, binary)
	f.Timeout = endToEndTimeout
	p := foxPair{t: t, peer: peer, page: foxTab{f, t}}
	f.Open(t, server.URL+enginetest.AssetPath+"test/engine.html")
	f.Wait(t, `globalThis.tab?.last("resetEnd")`)
	p.page.want(`tab.last("browserInfo").storage`, `"disk"`)
	p.page.run(fmt.Sprintf(`
		const script = document.createElement("script");
		script.type = "module";
		script.textContent = %q;
		document.head.append(script);`, pageProbe))
	f.Wait(t, `globalThis.probe`)
	// Runs before the cleanups that close Firefox and remove its log.
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		t.Logf("last events of the Go peer:\n%s", p.peer.lastEvents(20))
		log, err := os.ReadFile(f.Log)
		if err != nil {
			t.Log(err)
		}
		t.Logf("end of the log of Firefox:\n%s", log[max(0, len(log)-4096):])
		f.Timeout = 10 * time.Second
		t.Logf("last events of the browser:\n%s", enginetest.EvalFirefox[string](t, f,
			`[...tab.seen.filter(({type}) => type !== "progress").slice(-20), tab.last("progress"), tab.content,
				...globalThis.probe.problems].map((event) => JSON.stringify(event)).join("\n")`))
	})
	return p
}

// connect is enginePair.connect for Firefox.
func (p foxPair) connect(browserIsHost bool) {
	p.t.Helper()
	if browserIsHost {
		p.page.run(`tab.send("host")`)
		p.page.Wait(p.t, `tab.last("code")`)
		p.peer.join(enginetest.EvalFirefox[string](p.t, p.page.Firefox, `tab.last("code").code`))
	} else {
		p.page.run(fmt.Sprintf(`tab.send("join", {code: %q})`, p.peer.host()))
	}
	p.page.Wait(p.t, `tab.last("linkState")?.state === "connected"`)
	waitEvent(p.peer, "an open link", func(e rtc.LinkState) bool { return e.State == rtc.LinkConnected })
}

// wantAgreement is enginePair.wantAgreement for Firefox.
func (p foxPair) wantAgreement() map[string]clientItem {
	p.t.Helper()
	for limit := time.Now().Add(endToEndTimeout / 4); ; time.Sleep(50 * time.Millisecond) {
		inPage := enginetest.EvalFirefox[map[string]clientItem](p.t, p.page.Firefox, `tab.items()`)
		inPeer := p.peer.items()
		if maps.Equal(ownItems(inPage), atSender(inPeer)) && maps.Equal(ownItems(inPeer), atSender(inPage)) {
			return inPage
		}
		if time.Now().After(limit) {
			p.t.Errorf("the sides do not agree:\nbrowser %+v\nGo peer %+v", inPage, inPeer)
			return inPage
		}
	}
}

// wantStoredInFirefox is wantStored for Firefox.
func wantStoredInFirefox(t *testing.T, page foxTab, size int64) {
	t.Helper()
	got := enginetest.EvalFirefox[contentCount](t, page.Firefox, `tab.content`)
	t.Logf("not stored yet, at most: %d bytes in the page, %d in the worker, %d together, window %d",
		got.MostInPage, got.MostInWorker, got.MostHeld, transfer.Window)
	if got.Arrived != size || got.HandedOver != size || got.Stored != size {
		t.Errorf("content %+v, want %d bytes", got, size)
	}
	if got.MostHeld == 0 || got.MostHeld > transfer.Window {
		t.Errorf("%d bytes were not stored, want at most %d", got.MostHeld, transfer.Window)
	}
}

// waitSaved waits until Firefox has finished the files in its download folder,
// each of the given size, and returns their names. Until a download has ended,
// its content is in a .part file and the file itself is empty.
func waitSaved(t *testing.T, folder string, size int64) []string {
	t.Helper()
	for limit := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		entries, err := os.ReadDir(folder)
		if err != nil {
			t.Fatal(err)
		}
		var names, found []string
		finished := len(entries) > 0
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				finished = false // renamed just now
				continue
			}
			names = append(names, entry.Name())
			found = append(found, fmt.Sprintf("%s (%d bytes)", entry.Name(), info.Size()))
			finished = finished && !strings.HasSuffix(entry.Name(), ".part") && info.Size() == size
		}
		if finished {
			return names
		}
		if time.Now().After(limit) {
			t.Errorf("Firefox did not save %d bytes within a minute: %q", size, found)
			return nil
		}
	}
}

// TestEndToEndTransferInFirefox is TestEndToEndTransfer with the Firefox of
// $DROP_FIREFOX.
func TestEndToEndTransferInFirefox(t *testing.T) {
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" {
		t.Skip("set DROP_FIREFOX to a Firefox binary to transfer with it")
	}
	server, _, _ := feedServer(t)
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newFoxPair(t, binary, server)
		p.connect(browserIsHost)
		// Both sent the same public address to the server.
		p.page.want(`tab.last("linkState").lan`, "true")
		waitEvent(p.peer, "a link in the same network", func(e rtc.LinkState) bool {
			return e.State == rtc.LinkConnected && e.LAN && e.PeerName == "Browser"
		})
		t.Logf("link of Firefox: %s", enginetest.EvalFirefox[string](t, p.page.Firefox,
			`JSON.stringify({lan: tab.last("linkState").lan, ...probe.sizes()})`))

		const browserText, goText = "from the browser: ação 🎉\n", "from the Go peer: ação 🎉\n"
		p.page.run(fmt.Sprintf(`tab.send("addText", {text: %q})`, browserText))
		if _, err := p.peer.engine.AddText(goText); err != nil {
			t.Fatal(err)
		}
		p.page.run(fmt.Sprintf(`await tab.addGenerated("browser.bin", %d, %d)`, bigFile, browserSeed))
		p.page.Wait(t, `tab.last("ownItem", {name: "browser.bin"})`)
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
		if saved := waitSaved(t, p.page.Downloads, bigFile); saved != nil {
			if !slices.Equal(saved, []string{"go.bin"}) {
				t.Errorf("the browser saved %q", saved)
			} else {
				wantContent(t, filepath.Join(p.page.Downloads, "go.bin"), bigFile, goSeed)
				t.Logf("Firefox saved %q with the content of the Go peer", saved)
			}
		}
		wantStoredInFirefox(t, p.page, bigFile)

		items := p.wantAgreement()
		if got := states(items); len(items) != 4 || !slices.Equal(got, []string{"delivered", "done"}) {
			t.Errorf("%d items in the states %q: %+v", len(items), got, items)
		}
		for _, text := range []string{browserText, goText} {
			if !slices.ContainsFunc(slices.Collect(maps.Values(items)), func(item clientItem) bool { return item.Text == text }) {
				t.Errorf("no text %q in %+v", text, items)
			}
		}
		p.page.want(`probe.problems`, "[]")
	})
}
