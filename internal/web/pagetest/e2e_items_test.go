package pagetest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

const downloadAll = receivedTray + " [data-part=downloadAll]"

// Files from the dialog and from a drop arrive on the other device.
func TestEndToEndSendFiles(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"Relatório final.pdf": 3*mib + 7, "foto.jpg": 200_000})
		chosen, dropped := filepath.Join(dir, "Relatório final.pdf"), filepath.Join(dir, "foto.jpg")
		p.addFiles(chosen)
		p.waitToast("1 arquivo adicionado")
		p.waitSent("Relatório final.pdf", transfer.StateOffered)
		data := fileDrag(dropped)
		p.dragIn(data)
		p.wantText(overlay, text.DropTitle+" Vai para "+livePeerName)
		p.drop(data)
		p.wantVisible(overlay, false)
		p.waitSent("foto.jpg", transfer.StateOffered)

		for name, path := range map[string]string{"Relatório final.pdf": chosen, "foto.jpg": dropped} {
			offered := other.waitOffer(name)
			other.engine.Pull(offered.ID)
			wantSame(p.t, other.received(offered.ID), path)
			p.waitSent(name, transfer.StateDelivered)
		}
	})
}

// A file is downloaded with the button of its row.
func TestEndToEndReceiveFile(t *testing.T) {
	const name = "Áudio da reunião.m4a"
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		path := filepath.Join(writeLive(p.t, map[string]int64{name: 3*mib + 7}), name)
		own := other.add(path)
		p.waitRow("received", name, text.Size(3*mib+7))
		p.waitDownload(name, transfer.StateAvailable)
		p.act("received", name, "download")
		p.saved(name, path)
		p.wantDownloadAgain(name)
		other.waitOwn(0, own.ID, transfer.StateDelivered)
		other.wantHistory(0, own.ID, "queued", "sending", "sent", "delivered")
		p.wantReceivedFiles("1 arquivo")
	})
}

// Covers "Deleted by mistake" and "Interrupted second download in a row", and what
// both count in the statistics.
func TestEndToEndDownloadAgain(t *testing.T) {
	const name = "filme.mp4"
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		p.site.fast()
		other := p.connect()
		path := filepath.Join(writeLive(p.t, map[string]int64{name: 16 * mib}), name)
		own := other.add(path)
		p.act("received", name, "download")
		p.saved(name, path)
		p.wantDownloadAgain(name)
		other.waitOwn(0, own.ID, transfer.StateDelivered)
		p.wantReceivedFiles("1 arquivo")

		from := other.mark()
		p.act("received", name, "downloadAgain")
		p.saved(name, path)
		p.wantDownloadAgain(name)
		other.waitOwn(from, own.ID, transfer.StateDelivered)
		// The clients in Go count a file once until it is offered again.
		other.wantHistory(from, own.ID, "queued", "sending", "sent", "delivered")
		p.wantReceivedFiles("2 arquivos")

		p.site.slow(mib)
		from = other.mark()
		p.act("received", name, "downloadAgain")
		p.waitDownload(name, transfer.StateReceiving)
		p.cancelInBrowser(name, 3)
		p.waitCut(name)
		p.waitRow("received", name, text.DoneNote("interrupted"))
		p.waitDownload(name, transfer.StateDone)
		p.wantActions(p.rowOf("received", name), text.ActionDownloadAgain+": "+name, text.ActionRemove+": "+name)
		p.waitToast(text.DownloadInterrupted)
		other.waitOwn(from, own.ID, transfer.StateDelivered)
		other.wantHistory(from, own.ID, "queued", "sending", "delivered")
		p.wantReceivedFiles("2 arquivos")
	})
}

func TestEndToEndSendText(t *testing.T) {
	const words = "Rua das Palmeiras, 120\nO interfone está quebrado 🎉"
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		p.look("own")
		for _, selector := range addEntry("text", p.wide) {
			p.tap(selector)
		}
		p.waitVisible(textSheet, true)
		p.insert(words)
		p.tap(sendButton)
		p.waitVisible(textSheet, false)
		waitEvent(other, 0, "the text", func(e transfer.OfferReceived) bool {
			return e.Kind == transfer.KindText && e.Text == words
		})
		p.waitSent(words, transfer.StateDelivered)
	})
}

func TestEndToEndReceiveText(t *testing.T) {
	words := "Álbum: https://fotos.example/viagem.\njavascript:alert(1)\n" + strings.Repeat("mais uma linha\n", 14) + "fim"
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		if _, err := other.engine.AddText(words); err != nil {
			p.t.Fatal(err)
		}
		body := p.rowOf("received", words) + " [data-part=text]"
		p.waitVisible(body, true) // The first offer opens its tray.
		cut := `(() => { const {scrollHeight, clientHeight} = document.querySelector("` + body + `"); return scrollHeight > clientHeight; })()`
		if !p.is(cut) {
			p.t.Error("a text of 17 lines is not shortened")
		}
		p.act("received", words, "expand")
		p.Wait(p.t, "!"+cut)
		links := enginetest.Eval[[]string](p.t, p.Page, `Array.from(document.querySelectorAll("`+body+` a"),
			({href, target, rel}) => [href, target, rel].join(" "))`)
		if len(links) != 1 || links[0] != "https://fotos.example/viagem _blank noopener noreferrer" {
			p.t.Errorf("the links of the text are %q", links)
		}
		p.act("received", words, "copy")
		p.waitToast(text.TextCopied)
		p.wantClipboard(words)
	})
}

func TestEndToEndReceiveFolder(t *testing.T) {
	const folder = "Fotos da Viagem"
	names := []string{folder + "/capa.jpg", folder + "/Praia/ação 1.jpg", folder + "/Praia/Noite/b.jpg", folder + "/vazio.txt"}
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{names[0]: 300_000, names[1]: mib + 3, names[2]: 5, names[3]: 0})
		items := other.addFolder(filepath.Join(dir, folder), names...)
		p.waitRow("received", folder, "4 arquivos, "+text.Size(300_000+mib+3+5))
		p.wantNames("received", folder)

		crumbs := receivedTray + " [data-part=crumbs]"
		p.act("received", folder, "open")
		p.waitText(crumbs, folder)
		p.waitNames("received", "Praia", "capa.jpg", "vazio.txt")
		p.act("received", "Praia", "open")
		p.waitText(crumbs, "Praia em "+folder)
		p.waitNames("received", "Noite", "ação 1.jpg")
		p.tap(receivedTray + " [data-action=back]")
		p.tap(receivedTray + " [data-action=back]")
		p.waitVisible(crumbs, false)

		p.act("received", folder, "download")
		if got := p.savedZip(dir, names...); got != folder+".zip" {
			p.t.Errorf("the folder is saved as %q", got)
		}
		p.wantDownloadAgain(folder)
		for _, item := range items {
			other.waitOwn(0, item.ID, transfer.StateDelivered)
		}
	})
}

func TestEndToEndDropFolder(t *testing.T) {
	names := []string{"pasta/a.txt", "pasta/sub/ação.txt", "pasta/sub/mais/c.bin"}
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{names[0]: 10, names[1]: 200_000, names[2]: mib})
		data := fileDrag(filepath.Join(dir, "pasta"))
		p.dragIn(data)
		p.drop(data)
		p.waitToast("3 arquivos adicionados")
		p.waitSent("pasta", transfer.StateOffered)
		for _, name := range names {
			offered := other.waitOffer(name)
			other.engine.Pull(offered.ID)
			if got := other.received(offered.ID); got != filepath.Join(other.dir, name) {
				p.t.Errorf("%s lies at %s", name, got)
			}
			wantSame(p.t, filepath.Join(other.dir, name), filepath.Join(dir, name))
		}
		p.waitSent("pasta", transfer.StateDelivered)
	})
}

func TestEndToEndDownloadAll(t *testing.T) {
	names := []string{"um.txt", "dois.pdf", "Recibos/luz.pdf", "Recibos/2026/água.pdf"}
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{names[0]: 11, names[1]: 2 * mib, names[2]: 90_000, names[3]: 70_000})
		var ids []string
		for _, name := range names[:2] {
			ids = append(ids, other.add(filepath.Join(dir, name)).ID)
		}
		other.engine.AddFolder(filepath.Join(dir, "Recibos"))
		p.waitRow("received", "Recibos", "2 arquivos")
		p.waitNames("received", "um.txt", "dois.pdf", "Recibos")
		p.waitText(downloadAll, text.ActionDownloadAll)
		if p.wide {
			p.waitText(downloadAll, "(4 arquivos, ")
		}
		p.tap(downloadAll)
		if got := p.savedZip(dir, names...); !regexp.MustCompile(`^Drop-\d{4}-\d{2}-\d{2}-\d{4}\.zip$`).MatchString(got) {
			p.t.Errorf("the files are saved as %q", got)
		}
		for _, name := range []string{"um.txt", "dois.pdf", "Recibos"} {
			p.waitDownload(name, transfer.StateDone)
		}
		p.waitVisible(downloadAll, false)
		p.wantReceivedFiles("4 arquivos")
		for _, id := range ids {
			other.waitOwn(0, id, transfer.StateDelivered)
		}
	})
}

// The user cancels a running download: it is an offer again, the next one runs,
// and it can be downloaded later.
func TestEndToEndCancelDownload(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"filme.mp4": 32 * mib, "nota.txt": 500})
		film, note := filepath.Join(dir, "filme.mp4"), filepath.Join(dir, "nota.txt")
		own := other.add(film)
		other.add(note)
		p.act("received", "filme.mp4", "download")
		other.waitMoved(own.ID)
		p.waitBegun("filme.mp4", 1)
		p.act("received", "nota.txt", "download")
		p.act("received", "filme.mp4", "cancel")
		p.waitCut("filme.mp4")
		p.waitDownload("filme.mp4", transfer.StateAvailable)
		p.wantVisible(p.rowOf("received", "filme.mp4")+" [data-part=note]", false)
		other.waitOwn(0, own.ID, transfer.StateOffered)
		other.wantHistory(0, own.ID, "queued", "sending", "offered")
		p.saved("nota.txt", note)
		p.wantDownloadAgain("nota.txt")
		p.wantOnlySaved()
		if got := p.text("#toasts"); strings.Contains(got, text.DownloadInterrupted) {
			p.t.Errorf("the page says %q to the user who cancelled", got)
		}

		p.site.fast()
		p.act("received", "filme.mp4", "download")
		p.saved("filme.mp4", film)
		p.wantDownloadAgain("filme.mp4")
	})
}

// The user cancels a running download in the list of the browser.
func TestEndToEndCancelInTheBrowser(t *testing.T) {
	const name = "filme.mp4"
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		path := filepath.Join(writeLive(p.t, map[string]int64{name: 32 * mib}), name)
		own := other.add(path)
		p.act("received", name, "download")
		other.waitMoved(own.ID)
		p.cancelInBrowser(name, 1)
		p.waitCut(name)
		p.waitRow("received", name, text.OfferedNote("interrupted"))
		p.waitDownload(name, transfer.StateAvailable)
		p.waitToast(text.DownloadInterrupted)
		other.waitOwn(0, own.ID, transfer.StateOffered)
		other.wantHistory(0, own.ID, "queued", "sending", "offered")
		p.wantOnlySaved()

		p.site.fast()
		p.act("received", name, "download")
		p.saved(name, path)
		p.wantDownloadAgain(name)
		p.wantReceivedFiles("1 arquivo")
	})
}

// The user cancels a file that is being sent, so the other device cannot get it.
func TestEndToEndCancelUpload(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		p.site.slow(mib)
		other := p.connect()
		dir := writeLive(p.t, map[string]int64{"filme.mp4": 32 * mib})
		p.addFiles(filepath.Join(dir, "filme.mp4"))
		offered := other.waitOffer("filme.mp4")
		other.engine.Pull(offered.ID)
		other.waitMoved(offered.ID)
		p.waitSent("filme.mp4", transfer.StateSending)
		p.act("own", "filme.mp4", "cancel")
		p.waitNames("own")
		waitEvent(other, 0, "the end of the offer", func(e transfer.OfferRemoved) bool { return e.ID == offered.ID })
		if _, err := os.Stat(filepath.Join(other.dir, "filme.mp4")); err == nil {
			p.t.Error("the cancelled file lies in the download folder")
		}
	})
}

// An offer that the user takes out of the list is declined, unless they take that
// back in time.
func TestEndToEndRemoveOffer(t *testing.T) {
	atBothSizes(t, func(p *livePage) {
		other := p.connect()
		own := other.add(filepath.Join(writeLive(p.t, map[string]int64{"spam.exe": 9}), "spam.exe"))
		p.act("received", "spam.exe", "remove")
		p.waitNames("received")
		p.waitToast("Removido da lista")
		p.tap("#toasts button")
		p.waitNames("received", "spam.exe")
		p.act("received", "spam.exe", "remove")
		other.waitOwn(0, own.ID, transfer.StateDeclined)
		p.waitNames("received")
	})
}
