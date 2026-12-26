package desktop

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// foxTab is windowPage for the only tab of Firefox, which is the default browser
// of the fallback here. Each step sets t to its own test.
type foxTab struct {
	f *enginetest.Firefox
	t *testing.T
	// told are the lines of the console that the test has seen.
	told map[string]bool
}

// TestFallbackInFirefox is the fallback with the Firefox of $DROP_FIREFOX as the
// default browser, and a Go engine as the other device. The app has no browser
// for a window and runs on the real clock. It skips the test unless
// DROP_FIREFOX and DROP_DESKTOP_TESTS=1 are set.
//
// The dialogs of the fallback are those of the system, which the app opens
// itself: the test answers them in place of the user.
func TestFallbackInFirefox(t *testing.T) {
	binary := os.Getenv("DROP_FIREFOX")
	if binary == "" || os.Getenv("DROP_DESKTOP_TESTS") != "1" {
		t.Skip("set DROP_FIREFOX to a Firefox binary and DROP_DESKTOP_TESTS=1")
	}
	t.Setenv("DROP_WEB_TESTS", "1") // StartFirefox asks for it.

	signaling := &feedTest{T: t, feed: &feed{}}
	withSignaling(t)(signaling)
	wa := newWholeApp(t, signaling)
	wa.options.after = nil // How long the app waits for a tab is measured.
	downloads := filepath.Join(wa.home, "Downloads")

	f := enginetest.StartFirefox(t, binary, `user_pref("devtools.console.stdout.content", true);`)
	p := &foxTab{f: f, t: t, told: map[string]bool{}}
	// The first page of Firefox is one of its own, which takes no scripts.
	f.Open(t, "about:blank")
	p.checkCollector()

	wa.start()
	address := receive(t, "address", wa.opened)
	origin, _, _ := strings.Cut(address, "/open/")
	other := newOtherDevice(wa)

	// step runs one step of the visit, which reports its own failures.
	step := func(name string, run func(st *testing.T)) bool {
		return t.Run(name, func(st *testing.T) {
			p.t, wa.T, other.T = st, st, st
			defer func() {
				p.report()
				if st.Failed() {
					st.Logf("the page shows: %s", p.shows())
					st.Logf("log of the app:\n%s", wa.log())
				}
				p.t, wa.T, other.T = t, t, t
			}()
			run(st)
		})
	}

	if !step("a_ticket", func(st *testing.T) {
		p.open(address)
		if got := p.value(`location.href`); got != origin+"/" {
			st.Errorf("the address is %q, want %q", got, origin+"/")
		}
		p.reads(element("#fallbackNotice"), text.FallbackNotice)
		p.reads(element("#quitDrop"), text.QuitDrop)
		p.tap(button("#setupSheet", text.SetupNext))
		p.tap(button("#setupSheet", text.SetupStart))
		p.until("no sheet", `!document.querySelector("dialog[open]")`)
		// The app counts a start when a page has connected to it.
		eventually(st, "a connected page", func() bool { return wa.stored().Desktop.VisitCount == 1 })
		resp := load(st, http.MethodGet, address)
		if resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
			st.Errorf("the used ticket: status %d with %d cookies", resp.StatusCode, len(resp.Cookies()))
		}
	}) {
		return
	}

	linked := step("b_host", func(st *testing.T) {
		p.hosts(other)
	})

	if linked {
		step("c_receive", func(st *testing.T) {
			const name = "Áudio da reunião.m4a"
			path := filepath.Join(newFiles(st, map[string]int64{name: 3*mib + 7}), name)
			own := other.addFile(path)
			p.reads(rowOf("received", name), text.DownloadState(string(transfer.StateAvailable)))
			p.tap(action("received", name, text.ActionDownload))
			p.reads(rowOf("received", name), text.DownloadState(string(transfer.StateDone)))
			other.untilOwn(0, own.ID, transfer.StateDelivered)
			wantFiles(st, downloads, name)
			wantSame(st, filepath.Join(downloads, name), path)
			if saved := filesIn(st, p.f.Downloads); len(saved) != 0 {
				st.Errorf("Firefox saved %q itself", saved)
			}
		})

		step("d_send_file", func(st *testing.T) {
			const name = "Relatório final.pdf"
			const input = `document.querySelector("#addTools [data-pick=files]")`
			path := filepath.Join(newFiles(st, map[string]int64{name: 3*mib + 7}), name)
			p.value(input + `.addEventListener("click", ({target}) => { target.dataset.asked = "yes"; })`)
			wa.chosen <- []string{path} // what the user chooses in the dialog of the system
			p.tap(element("[data-tray=own] footer [data-add=files]"))
			p.reads(rowOf("own", name), text.SentState(string(transfer.StateOffered)))
			if len(wa.chosen) != 0 {
				st.Error("the app opened no dialog")
			}
			if p.is(input + `.dataset.asked`) {
				st.Error("the page also opened the dialog of the browser")
			}
			other.pull(name, path)
			p.reads(rowOf("own", name), text.SentState(string(transfer.StateDelivered)))
		})

		step("e_send_text", func(st *testing.T) {
			const words = "Rua das Palmeiras, 120\nO interfone está quebrado 🎉"
			p.tap(element("[data-tray=own] footer [data-add=text]"))
			p.until("the focus on the text field", `document.activeElement?.id === "draft"`)
			p.f.SendKeys(st, "#draft", words)
			p.tap(element("#sendText"))
			untilEvent(other, 0, "the text", func(e transfer.OfferReceived) bool {
				return e.Kind == transfer.KindText && e.Text == words
			})
			p.reads(rowOf("own", words), text.SentState(string(transfer.StateDelivered)))
		})
	}

	ended := step("f_tab_closed", func(st *testing.T) {
		from := other.mark()
		begun := time.Now()
		p.f.Open(st, "about:blank") // For the app, this is what a closed tab is.
		wa.stillRuns(awayLimit / 2)
		if linked {
			end := untilEvent(other, from, "the end of the session", func(rtc.SessionEnded) bool { return true })
			st.Logf("the other device was told of the end after %v: %+v", time.Since(begun), end)
			if end.Outcome != rtc.OutcomeEnded {
				st.Errorf("the session of the other device ended with %+v", end)
			}
		}
		wa.ends(0, "")
		took := time.Since(begun)
		st.Logf("the app ended %v after the page of the tab was left", took)
		if took < awayLimit || took > awayLimit+5*time.Second {
			st.Errorf("the app ended after %v, want about %v", took, awayLimit)
		}
		wa.isFree()
	})
	if !ended {
		wa.cancel()
		receive(t, "end of the app", wa.code)
	}
	other.leave()

	step("g_open_again_and_quit", func(st *testing.T) {
		wa.T = t // The app runs until the test ends, not only this step.
		wa.start()
		wa.T = st
		first := receive(st, "address", wa.opened)
		p.open(first)
		p.until("the start screen", `document.querySelector("#host:enabled") && !document.querySelector("dialog[open]")`)

		// "Tab closed just before": the user starts the program again.
		p.f.Open(st, "about:blank")
		wa.stillRuns(awayLimit / 5)
		if code := wa.second(); code != 0 {
			st.Fatalf("the second start: code %d, stderr %q", code, wa.stderr.String())
		}
		second := receive(st, "address of the second start", wa.opened)
		if second == first {
			st.Error("the ticket came again")
		}
		p.open(second)
		again := newOtherDevice(wa)
		p.hosts(again)
		wa.stillRuns(awayLimit + time.Second)

		p.tap(element("#quitDrop"))
		p.reads(element("#desktopGone h1"), text.AppEnded)
		p.reads(element("#desktopGoneHint"), text.AppEndedHint)
		again.wantBye()
		wa.ends(0, "")
		wa.isFree()
	})
}

// stillRuns checks that the app does not end during d.
func (wa *wholeApp) stillRuns(d time.Duration) {
	wa.Helper()
	select {
	case code := <-wa.code:
		wa.code <- code // for those that wait for the end
		wa.Fatalf("the app ended with code %d within %v", code, d)
	case <-time.After(d):
	}
}

// open loads an address in the tab, as the default browser does.
func (p *foxTab) open(address string) {
	p.t.Helper()
	begun := time.Now()
	p.f.Open(p.t, address)
	p.until("a started page", `document.documentElement?.dataset.drop === "started"`)
	p.t.Logf("the page started after %v", time.Since(begun).Round(100*time.Millisecond))
}

// value evaluates an expression whose value is a text or is not used.
func (p *foxTab) value(expression string) string {
	p.t.Helper()
	return enginetest.EvalFirefox[string](p.t, p.f, `String(`+expression+`)`)
}

func (p *foxTab) is(condition string) bool {
	p.t.Helper()
	return enginetest.EvalFirefox[bool](p.t, p.f, `Boolean(`+condition+`)`)
}

func (p *foxTab) shows() string {
	p.t.Helper()
	return p.value(`document.body?.innerText.replace(/\s+/g, " ").trim()`)
}

// until is eventually for a condition of the page, and tells what the page shows
// when it does not become true.
func (p *foxTab) until(what, condition string) {
	p.t.Helper()
	for limit := time.Now().Add(feedLimit); !p.is(condition); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			p.t.Fatalf("no %s: the page shows %q", what, p.shows())
		}
	}
}

// reads waits until an element shows a text.
func (p *foxTab) reads(find, want string) {
	p.t.Helper()
	p.until(fmt.Sprintf("%s that reads %q", find, want), fmt.Sprintf(`((element) =>
		element?.checkVisibility({visibilityProperty: true}) && element.innerText.includes(%q))(%s)`, want, find))
}

// tap clicks an element with the mouse as soon as nothing covers it. Marionette
// finds elements by a selector only, so the element of the expression gets a mark.
func (p *foxTab) tap(find string) {
	p.t.Helper()
	p.until("something to click: "+find, `((element) => {
		if (!element?.checkVisibility({visibilityProperty: true}) || element.disabled) return false;
		element.scrollIntoView({block: "nearest"});
		const {x, y, width, height} = element.getBoundingClientRect();
		if (!element.contains(document.elementFromPoint(x + width / 2, y + height / 2))) return false;
		document.querySelector("[data-test-tap]")?.removeAttribute("data-test-tap");
		element.setAttribute("data-test-tap", "");
		return true;
	})(`+find+`)`)
	p.f.Click(p.t, "[data-test-tap]")
}

// hosts creates a code on the page and lets the other device join with it.
func (p *foxTab) hosts(other *otherDevice) {
	p.t.Helper()
	p.tap(button("#home", text.MenuHost))
	const code = `document.querySelector("#waiting [data-part=code]")?.textContent`
	p.until("a code", `/^\d{4}$/.test(`+code+`)`)
	other.join(p.value(code))
	p.reads(element("#strip [data-part=linkState]"), text.LinkState(rtc.LinkConnected))
	p.reads(element("#peer"), otherName)
	computer, err := os.Hostname()
	if err != nil {
		p.t.Fatal(err)
	}
	if name := other.untilLinked().PeerName; name != computer {
		p.t.Errorf("the other device is connected to %q, want %q", name, computer)
	}
}

// checkCollector makes sure that a page with problems would be noticed: by the
// console of the browser, and by what Firefox prints.
func (p *foxTab) checkCollector() {
	p.t.Helper()
	const script = `<script>console.error("written");throw new Error("thrown")</script>`
	p.f.Open(p.t, "data:text/html,"+url.PathEscape(script))
	for limit := time.Now().Add(feedLimit); ; time.Sleep(50 * time.Millisecond) {
		got := strings.Join(append(p.f.Problems(p.t, "data:"), p.printed()...), "\n")
		// The words alone are in the address of the page, which each message names.
		if strings.Contains(got, `console.error: "written"`) && strings.Contains(got, "Error: thrown") {
			break
		}
		if time.Now().After(limit) {
			p.t.Fatalf("the problems of a page are not noticed: %q", got)
		}
	}
	for _, line := range p.printed() {
		p.told[line] = true
	}
}

// printed returns the lines that pages wrote with console methods.
func (p *foxTab) printed() (lines []string) {
	p.t.Helper()
	log, err := os.ReadFile(p.f.Log)
	if err != nil {
		p.t.Fatal(err)
	}
	for line := range strings.Lines(string(log)) {
		if strings.HasPrefix(line, "console.") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return lines
}

// report fails the step for each new problem of a page of the app, whose origins
// differ only in their port.
func (p *foxTab) report() {
	p.t.Helper()
	for _, line := range append(p.f.Problems(p.t, "http://127.0.0.1:"), p.printed()...) {
		if p.told[line] {
			continue
		}
		p.told[line] = true
		// A warning, such as one of the style sheet, breaks nothing.
		if strings.HasPrefix(line, "warning: ") {
			p.t.Log(line)
		} else {
			p.t.Errorf("console of Firefox: %s", line)
		}
	}
}
