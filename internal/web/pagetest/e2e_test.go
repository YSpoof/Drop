package pagetest

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"drop/internal/rtc"
	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

// The end-to-end tests drive the real page against the real server, with a Go
// engine as the other device. Chrome offers no address of the loopback interface,
// so a network namespace for them needs another one, such as a dummy.

// The page creates a code, and the other device joins with what the page shows.
// What was added before is offered then.
func TestEndToEndHost(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		other := newGoPeer(p.t, p.site)
		dir := writeLive(p.t, map[string]int64{"cedo.txt": 20})
		p.firstVisit()
		code := p.host()
		p.wantScreen("waiting")
		p.tap("#copyLink")
		p.waitToast(text.LinkCopied)
		p.wantClipboard(p.site.url + "/?c=" + code)
		p.addFiles(filepath.Join(dir, "cedo.txt"))
		p.waitSent("cedo.txt", transfer.StateOffered)

		other.join(code)
		p.waitConnected(other, 0)
		p.wantScreen("transfer")
		p.wantText("[data-part=lan]", text.LabelLAN)
		if got := other.waitLink(0); got.PeerName != text.NewShellTexts().Devices["linux"] || !got.LAN {
			p.t.Errorf("the Go peer is connected to %+v", got)
		}
		other.waitOffer("cedo.txt")
	})
}

func TestEndToEndJoinByCode(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		p.connect()
		p.wantScreen("transfer")
		p.wantText("[data-part=lan]", text.LabelLAN)
	})
}

func TestEndToEndJoinByLink(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		other := newGoPeer(p.t, p.site)
		p.open("/?c=" + other.host())
		p.wantAddress("/")
		p.waitConnected(other, 0)
		p.wantScreen("transfer")
		p.wantNoSheet()
	})
}

// otherCode returns the n-th code after one, from 1.
func otherCode(t *testing.T, code string, n int) string {
	t.Helper()
	var number int
	if _, err := fmt.Sscanf(code, "%d", &number); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%04d", (number+n)%10_000)
}

// A code that nobody holds, and then the right one.
func TestEndToEndWrongCode(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		other := newGoPeer(p.t, p.site)
		code := other.host()
		wrong := otherCode(p.t, code, 1)
		p.firstVisit()
		p.enterCode(wrong)
		p.waitText(failure, "Não achamos o código "+wrong+". Confira os números no outro dispositivo.")
		p.wantScreen("home")
		p.wantField(wrong)
		p.enterCode(code)
		p.waitConnected(other, 0)
	})
}

// The server refuses every code for a minute after five wrong ones.
func TestEndToEndTooManyWrongCodes(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		other := newGoPeer(p.t, p.site)
		code := other.host()
		p.firstVisit()
		for n := range 5 {
			wrong := otherCode(p.t, code, n+1)
			p.enterCode(wrong)
			p.waitText(failure, wrong)
		}
		p.enterCode(code)
		p.waitText(failure, "Muitas tentativas.")
		p.waitText("#codeWait", "Aguarde")
		p.wantScreen("home")
		p.wantVisible(codeField+":disabled", true)
	})
}

// The page leaves while files are on their way. The next device is offered nothing
// of this session.
func TestEndToEndLeaveDuringTransfers(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"grande.bin": 32 * mib, "depois.bin": mib, "minha.txt": 30})
		p.addFiles(filepath.Join(dir, "minha.txt"))
		other.waitOffer("minha.txt")
		big := other.add(filepath.Join(dir, "grande.bin"))
		other.add(filepath.Join(dir, "depois.bin"))
		p.act("received", "grande.bin", "download")
		other.waitMoved(big.ID)
		p.act("received", "depois.bin", "download")
		p.waitDownload("depois.bin", transfer.StatePulled)

		p.tap(leaveButton)
		p.waitText(leaveSheet+" h2", text.ConfirmLeaveTitle)
		p.waitText(leaveSheet+" p", "2 arquivos ainda não terminaram. "+text.LeaveKeeps)
		p.tap("#stay")
		p.waitVisible(leaveSheet, false)
		p.wantText(link, text.LinkState("connected"))
		p.wantScreen("transfer")

		p.tap(leaveButton)
		p.tap("#leaveNow")
		p.wantScreen("home")
		other.waitEnded(rtc.OutcomeEnded)
		p.waitCut("grande.bin")
		p.wantNothingOfTheLastSession()
	})
}

// The page leaves while a folder arrives as a zip: all of it is lost, also the
// files whose content has arrived.
func TestEndToEndLeaveDuringZip(t *testing.T) {
	names := []string{"Fotos/a.jpg", "Fotos/b.jpg", "Fotos/c.jpg"}
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{names[0]: mib, names[1]: 16 * mib, names[2]: mib})
		items := other.addFolder(filepath.Join(dir, "Fotos"), names...)
		p.waitRow("received", "Fotos", "3 arquivos")
		p.act("received", "Fotos", "download")
		p.waitBegun("Fotos.zip", 1)
		p.waitRow("received", "Fotos", "1 de 3")

		p.tap(leaveButton)
		p.waitText(leaveSheet+" p", "3 arquivos ainda não terminaram. "+text.LeaveKeeps)
		p.tap("#leaveNow")
		p.wantScreen("home")
		other.waitEnded(rtc.OutcomeEnded)
		p.waitCut("Fotos.zip")
		p.wantOnlySaved()
		for name, item := range items {
			if got := other.history(0, item.ID); slices.Contains(got, "delivered") {
				p.t.Errorf("the Go peer had %s as %q", name, got)
			}
		}
		p.wantNothingOfTheLastSession()
		p.wantReceivedFiles("Nenhum arquivo")
	})
}

// Nothing runs, so the page does not ask.
func TestEndToEndLeave(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"minha.txt": 30, "deles.txt": 40})
		p.addFiles(filepath.Join(dir, "minha.txt"))
		other.waitOffer("minha.txt")
		other.add(filepath.Join(dir, "deles.txt"))
		p.act("received", "deles.txt", "download")
		p.saved("deles.txt", filepath.Join(dir, "deles.txt"))
		p.waitDownload("deles.txt", transfer.StateDone)
		p.waitIdle()
		p.tap(leaveButton)
		p.wantScreen("home")
		p.wantVisible(leaveSheet, false)
		other.waitEnded(rtc.OutcomeEnded)
		p.wantNothingOfTheLastSession()
	})
}

// The user leaves at the moment in which the row says that the last file is
// complete. The browser can still be saving it then, and it arrives whole.
func TestEndToEndLeaveRightAfterATransfer(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"deles.bin": 2 * mib})
		p.rowOf("received", other.add(filepath.Join(dir, "deles.bin")).Name)
		enginetest.Eval[any](p.t, p.Page, fmt.Sprintf(`new MutationObserver((_, observer) => {
			if (!document.getElementById("receivedTray").textContent.includes(%q)) return;
			observer.disconnect();
			document.getElementById("leave").click();
			window.hasLeft = true;
		}).observe(document.getElementById("receivedTray"), {subtree: true, childList: true, characterData: true})`,
			text.DownloadState("done")))
		p.act("received", "deles.bin", "download")
		p.Wait(p.t, "window.hasLeft")
		p.do("")
		p.wantVisible(leaveSheet, false)
		p.wantScreen("home")
		// The end of the test closes the browser, which cancels a running download.
		p.saved("deles.bin", filepath.Join(dir, "deles.bin"))
	})
}

// wantNothingOfTheLastSession connects the page to another device after a
// session. Requirement "Lists on the way home".
func (p *livePage) wantNothingOfTheLastSession() {
	p.t.Helper()
	p.waitVisible("#waitingItems", false)
	next := newGoPeer(p.t, p.site)
	next.join(p.host())
	p.waitConnected(next, 0)
	waitEvent(next, 0, "the end of the first offers", func(transfer.OffersEnded) bool { return true })
	if got := seen[transfer.OfferReceived](next); len(got) > 0 {
		p.t.Errorf("the next device was offered %+v", got)
	}
	p.wantNames("own")
	p.wantNames("received")
}

// The other user ends the session while a file is on its way.
func TestEndToEndPeerEndsSession(t *testing.T) {
	const words = "Chego às 8.\nLeva a chave?"
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"grande.bin": 32 * mib, "outra.bin": mib})
		if _, err := other.engine.AddText(words); err != nil {
			p.t.Fatal(err)
		}
		big := other.add(filepath.Join(dir, "grande.bin"))
		other.add(filepath.Join(dir, "outra.bin"))
		p.rowOf("received", "outra.bin")
		p.act("received", "grande.bin", "download")
		other.waitMoved(big.ID)
		other.session.End()
		other.waitEnded(rtc.OutcomeEnded)

		p.waitCut("grande.bin")
		p.waitText(endedPanel, "O outro dispositivo encerrou a sessão.")
		p.wantScreen("transfer")
		p.wantText(link, text.LinkState("ended"))
		p.wantVisible(retryButton, false)
		p.waitRow("received", "grande.bin", text.Failed(text.FailReason(transfer.ReasonSessionEnded)))
		p.wantVisible(receivedTray+" li [data-action=download], "+receivedTray+" li [data-action=retry]", false)
		p.act("received", words, "copy")
		p.waitToast(text.TextCopied)
		p.wantClipboard(words)

		p.tap(goHome)
		p.wantScreen("home")
		p.wantVisible(leaveSheet, false)
		p.waitVisible(hostButton+":enabled", true)
	})
}

// The network between the devices is gone for a while in the middle of a
// transfer in each direction. The download of the browser is lost, and that of
// the native engine goes on.
func TestEndToEndLostLink(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"para mim.bin": 16 * mib, "para ti.bin": 16 * mib})
		mine, theirs := filepath.Join(dir, "para mim.bin"), filepath.Join(dir, "para ti.bin")
		p.addFiles(theirs)
		offered := other.waitOffer("para ti.bin")
		other.engine.Pull(offered.ID)
		own := other.add(mine)
		p.act("received", "para mim.bin", "download")
		other.waitMoved(own.ID)
		other.waitMoved(offered.ID)

		from := other.mark()
		p.site.cut()
		p.waitText(link, text.LinkState("reconnecting"))
		p.wantText("#reconnecting", text.ConnectionLost+" "+text.DownloadsStopped)
		p.waitCut("para mim.bin")
		p.waitRow("received", "para mim.bin", text.OfferedNote("interrupted"))
		p.waitDownload("para mim.bin", transfer.StateAvailable)
		p.waitToast(text.DownloadInterrupted)
		p.waitSent("para ti.bin", transfer.StateOffered)
		p.wantVisible("#trays li[data-speed]", false)
		waitEvent(other, from, "the loss of the link", func(e rtc.LinkState) bool { return e.State == rtc.LinkReconnecting })

		p.site.fast()
		p.site.mend()
		p.waitConnected(other, from)
		p.waitVisible("#reconnecting", false)
		wantSame(p.t, other.received(offered.ID), theirs)
		p.waitSent("para ti.bin", transfer.StateDelivered)
		// Nothing begins again by itself.
		p.waitRow("received", "para mim.bin", text.OfferedNote("interrupted"))
		if got := other.history(from, own.ID); slices.Contains(got, "queued") {
			p.t.Errorf("the Go peer had the lost file as %q", got)
		}
		p.wantOnlySaved()

		p.act("received", "para mim.bin", "download")
		p.saved("para mim.bin", mine)
		p.wantDownloadAgain("para mim.bin")
		other.waitOwn(from, own.ID, transfer.StateDelivered)
		p.wantNames("own", "para ti.bin")
		p.wantNames("received", "para mim.bin")
	})
}

func TestEndToEndReloadOfHost(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := newGoPeer(p.t, p.site)
		p.firstVisit()
		code := p.host()
		other.join(code)
		p.waitConnected(other, 0)
		p.reloadDuringTransfer(other)
	})
}

func TestEndToEndReloadOfGuest(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		p.reloadDuringTransfer(p.connect())
	})
}

// reloadDuringTransfer loads the page again while a file arrives. Requirement
// "Session after a reload".
func (p *livePage) reloadDuringTransfer(other *goPeer) {
	p.t.Helper()
	dir := writeLive(p.t, map[string]int64{"pronta.bin": 100_000, "grande.bin": 32 * mib, "minha.txt": 30})
	done, big := filepath.Join(dir, "pronta.bin"), filepath.Join(dir, "grande.bin")
	p.addFiles(filepath.Join(dir, "minha.txt"))
	mine := other.waitOffer("minha.txt")
	ready := other.add(done)
	p.act("received", "pronta.bin", "download")
	p.saved("pronta.bin", done)
	p.waitDownload("pronta.bin", transfer.StateDone)
	own := other.add(big)
	p.act("received", "grande.bin", "download")
	other.waitMoved(own.ID)
	p.waitBegun("grande.bin", 1)

	from := other.mark()
	p.Reload(p.t)
	p.waitCut("grande.bin")
	if got := p.questions(); got != 1 {
		p.t.Errorf("the browser asked %d times before the reload, want once", got)
	}
	p.Wait(p.t, started)
	p.waitToast("1 arquivo precisa ser escolhido de novo.")
	p.waitConnected(other, from)
	p.wantScreen("transfer")
	p.wantAddress("/")
	waitEvent(other, from, "the lost offer", func(e transfer.OfferRemoved) bool { return e.ID == mine.ID })

	// The finished file is confirmed, and the other one is an offer.
	p.wantDownloadAgain("pronta.bin")
	p.waitDownload("grande.bin", transfer.StateAvailable)
	p.wantOnlySaved()
	p.site.fast()

	// Automatic download takes only what has not arrived yet, also after one more
	// reload.
	p.openMenu(settingsSheet)
	p.tap(autoToggle)
	p.tap(saveSettings)
	p.waitVisible(settingsSheet, false)
	p.saved("grande.bin", big)
	p.wantDownloadAgain("grande.bin")
	other.waitOwn(from, own.ID, transfer.StateDelivered)
	p.wantReceivedFiles("2 arquivos")
	p.waitIdle()
	from = other.mark()
	p.Reload(p.t)
	if got := p.questions(); got != 1 {
		p.t.Errorf("the browser asked %d times, want once: nothing ran before the second reload", got)
	}
	p.Wait(p.t, started)
	p.waitConnected(other, from)
	p.wantDownloadAgain("pronta.bin")
	p.wantDownloadAgain("grande.bin")
	time.Sleep(2 * time.Second) // Automatic download waits a second for more offers.
	for _, id := range []string{ready.ID, own.ID} {
		if got := other.history(from, id); slices.Contains(got, "queued") {
			p.t.Errorf("the Go peer sent a finished file again: %q", got)
		}
	}
	p.wantReceivedFiles("2 arquivos")
	p.wantNames("own")
	if got := enginetest.Eval[int](p.t, p.Page, `document.querySelectorAll("#receivedTray li").length`); got != 2 {
		p.t.Errorf("%d rows are received, want 2", got)
	}
}
