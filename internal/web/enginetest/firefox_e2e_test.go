package enginetest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"drop/internal/web/enginetest"
)

// TestEndToEndTransferInFirefox is TestEndToEndTransfer with the Firefox of
// $DROP_FIREFOX.
func TestEndToEndTransferInFirefox(t *testing.T) {
	server, _, _ := feedServer(t)
	roles(t, func(t *testing.T, browserIsHost bool) {
		p := newEnginePair(t, startFirefox(t), server)
		testTransfer(t, p, browserIsHost)
		t.Logf("link of Firefox: %s", p.page.json(`({lan: tab.last("linkState").lan, ...probe.sizes()})`))
	})
}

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
	if got := p.json(expression); got != want {
		p.t.Errorf("%s is %s, want %s", expression, got, want)
	}
}

func (p foxTab) json(expression string) string {
	p.t.Helper()
	return enginetest.EvalFirefox[string](p.t, p.Firefox, `Promise.resolve(`+expression+`).then((value) => JSON.stringify(value) ?? "null")`)
}

func (p foxTab) limit(timeout time.Duration) { p.Timeout = timeout }

type firefoxBrowser struct{ *enginetest.Firefox }

// startFirefox starts the Firefox of $DROP_FIREFOX, or skips the test.
func startFirefox(t *testing.T) *firefoxBrowser {
	t.Helper()
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" {
		t.Skip("set DROP_FIREFOX to a Firefox binary to transfer with it")
	}
	// The tests that cut a link lead it through relays, which need real addresses.
	return &firefoxBrowser{enginetest.StartFirefox(t, binary,
		`user_pref("media.peerconnection.ice.obfuscate_host_addresses", false);`)}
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

func (b *firefoxBrowser) open(t *testing.T, server *enginetest.Server, page string) engineTab {
	t.Helper()
	tab := foxTab{b.Firefox, t}
	b.Timeout = endToEndTimeout
	b.Open(t, server.URL+enginetest.AssetPath+"test/"+page)
	tab.Wait(t, `globalThis.tab?.last("resetEnd")`)
	tab.run(fmt.Sprintf(`
		const script = document.createElement("script");
		script.type = "module";
		script.textContent = %q;
		document.head.append(script);`, pageProbe))
	tab.Wait(t, `globalThis.probe`)
	t.Cleanup(func() {
		tab.want(`probe.problems`, "[]")
		if !t.Failed() {
			return
		}
		log, err := os.ReadFile(b.Log)
		if err != nil {
			t.Log(err)
		}
		t.Logf("end of the log of Firefox:\n%s", log[max(0, len(log)-4096):])
	})
	return tab
}

// firefoxNumber is what Firefox puts into a name that is taken.
var firefoxNumber = regexp.MustCompile(`\(\d+\)(\.\w+)?$`)

func (b *firefoxBrowser) saved(t *testing.T) []savedFileState {
	t.Helper()
	var all []savedFileState
	for _, file := range enginetest.DownloadsInFirefox(t, b.Firefox) {
		state := file.State
		if state == "canceled" || state == "failed" {
			state = savedCut
		}
		all = append(all, savedFileState{
			Name: firefoxNumber.ReplaceAllString(file.Name, "$1"), State: state, Path: filepath.Join(b.Downloads, file.Name),
		})
	}
	return all
}

func (b *firefoxBrowser) stopWorkers(t *testing.T) {
	t.Helper()
	enginetest.StopWorkersInFirefox(t, b.Firefox)
}
