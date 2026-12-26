package desktop

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"drop/internal/config"
	"drop/internal/text"
	"drop/internal/transfer"
)

// The end-to-end tests use the app as its user does: with the real page in a real
// window, and a Go engine as the other device.

// The app creates a code, and the other device joins with what the page shows. It
// gets the files and the folder that were dropped onto the window: "Two files and
// a folder" of the dropped files, and "Statistics" for what is sent.
func TestEndToEndHost(t *testing.T) {
	ua := newUserApp(t)
	ua.firstStart()
	other := newOtherDevice(ua.wholeApp)
	ua.hosts(other)

	sizes := map[string]int64{
		"Relatório final.pdf": 3*mib + 7, "a+b %20 ç.txt": 20,
		"Fotos/capa.jpg": 200_000, "Fotos/Praia/ação.jpg": mib,
	}
	dir := newFiles(t, sizes)
	ua.drop(filepath.Join(dir, "Relatório final.pdf"), filepath.Join(dir, "a+b %20 ç.txt"), filepath.Join(dir, "Fotos"))
	for _, name := range []string{"Relatório final.pdf", "a+b %20 ç.txt", "Fotos"} {
		ua.readsSent(name, transfer.StateOffered)
	}
	ua.reads(element("#watchedFolders"), "Fotos")
	ua.reads(element("#watchedFolders"), text.WatchedFolder)
	for name := range sizes {
		other.pull(name, filepath.Join(dir, name))
	}

	// The folder is watched.
	const later = "Fotos/Praia/depois.jpg"
	addContent(t, filepath.Join(dir, later), 70_000)
	sizes[later] = 70_000
	other.pull(later, filepath.Join(dir, later))
	for _, name := range []string{"Relatório final.pdf", "a+b %20 ç.txt", "Fotos"} {
		ua.readsSent(name, transfer.StateDelivered)
	}
	wantFiles(t, other.dir, slices.Collect(maps.Keys(sizes))...)
	wantFiles(t, ua.downloads())

	want := config.TransferStats{UploadFiles: int64(len(sizes))}
	for _, size := range sizes {
		want.UploadBytes += size
	}
	ua.readsTotals(want)
	ua.close()
}

// The user types the code of the other device, and downloads two files and a
// folder with one button: "Folder received", "Show in folder", "Open the download
// folder", "Link in a received text", and "Statistics" for what is received, also
// after a second start in which the same device offers the same files.
func TestEndToEndJoin(t *testing.T) {
	const words = "Endereço da festa: https://festa.example/mapa"
	ua := newUserApp(t)
	ua.firstStart()
	other := newOtherDevice(ua.wholeApp)
	ua.joins(other)

	sizes := map[string]int64{
		"Áudio da reunião.m4a": 3*mib + 7, "a+b %20 ç.txt": 20,
		"fotos/a.jpg": 200_000, "fotos/viagem/b.jpg": mib,
	}
	dir := newFiles(t, sizes)
	offer := func(other *otherDevice) {
		other.addFile(filepath.Join(dir, "Áudio da reunião.m4a"))
		other.addFile(filepath.Join(dir, "a+b %20 ç.txt"))
		other.engine.AddFolder(filepath.Join(dir, "fotos"))
	}
	offer(other)
	if _, err := other.engine.AddText(words); err != nil {
		t.Fatal(err)
	}
	ua.reads(rowOf("received", words), words)
	names := []string{"Áudio da reunião.m4a", "a+b %20 ç.txt", "fotos"}
	for _, name := range names {
		ua.readsReceived(name, transfer.StateAvailable)
	}
	ua.reads(button("#receivedTray", text.ActionDownloadAll), "(4 arquivos, ")
	ua.tap(button("#receivedTray", text.ActionDownloadAll))
	for _, name := range names {
		ua.readsReceived(name, transfer.StateDone)
	}
	wantFiles(t, ua.downloads(), slices.Collect(maps.Keys(sizes))...)
	want := config.TransferStats{DownloadFiles: int64(len(sizes))}
	for name, size := range sizes {
		wantSame(t, filepath.Join(ua.downloads(), name), filepath.Join(dir, name))
		want.DownloadBytes += size
	}

	ua.tap(action("received", "a+b %20 ç.txt", text.ShowInFolder))
	ua.wantOpened(ua.downloads())
	ua.tap(rowOf("received", "fotos") + `?.querySelector("[data-action=open]")`)
	ua.tap(action("received", "a.jpg", text.ShowInFolder))
	ua.wantOpened(filepath.Join(ua.downloads(), "fotos"))
	ua.tap(element("[data-tray=received] [data-action=back]"))
	ua.tap(rowOf("received", words) + `?.querySelector("a")`)
	ua.wantOpened("https://festa.example/mapa")
	ua.menu(text.MenuSettings)
	ua.reads(element("#downloadDirPath"), ua.downloads())
	ua.tap(button("#settingsSheet", text.OpenDownloads))
	ua.wantOpened(ua.downloads())
	ua.closeSheet()

	// "File moved away"
	if err := os.Remove(filepath.Join(ua.downloads(), "a+b %20 ç.txt")); err != nil {
		t.Fatal(err)
	}
	ua.tap(action("received", "a+b %20 ç.txt", text.ShowInFolder))
	ua.reads(element("#toasts"), text.NewDesktopFailures().Reasons["gone"])
	addContent(t, filepath.Join(ua.downloads(), "a+b %20 ç.txt"), 20)
	copyTime(t, filepath.Join(ua.downloads(), "a+b %20 ç.txt"), filepath.Join(dir, "a+b %20 ç.txt"))

	ua.readsTotals(want)
	ua.close()
	other.leave()

	ua.start()
	ua.open()
	ua.readsTotals(want)
	again := newOtherDevice(ua.wholeApp)
	ua.joins(again)
	offer(again)
	for _, name := range names {
		ua.readsReceived(name, transfer.StateDone)
	}
	wantFiles(t, ua.downloads(), slices.Collect(maps.Keys(sizes))...)
	ua.readsTotals(want)
	ua.close()
	if stored := ua.stored().TransferStats; stored != want {
		t.Errorf("the stored totals are %+v after the end, want %+v", stored, want)
	}
}

// copyTime gives a file the modification time of another one.
func copyTime(t *testing.T, path, from string) {
	t.Helper()
	info, err := os.Stat(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
}

// With automatic download, which the user switches on in the settings, files are
// stored without a click.
func TestEndToEndAutomaticDownload(t *testing.T) {
	ua := newUserApp(t)
	ua.firstStart()
	ua.menu(text.MenuSettings)
	ua.tap(element("#autoDownload"))
	ua.tap(button("#settingsSheet", text.Save))
	ua.until(`!document.querySelector("dialog[open]")`)
	other := newOtherDevice(ua.wholeApp)
	ua.joins(other)

	dir := newFiles(t, map[string]int64{"um.pdf": 2 * mib, "dois.txt": 11})
	for _, name := range []string{"um.pdf", "dois.txt"} {
		own := other.addFile(filepath.Join(dir, name))
		ua.readsReceived(name, transfer.StateDone)
		other.untilOwn(0, own.ID, transfer.StateDelivered)
		wantSame(t, filepath.Join(ua.downloads(), name), filepath.Join(dir, name))
	}
	wantFiles(t, ua.downloads(), "um.pdf", "dois.txt")
	ua.readsTotals(config.TransferStats{DownloadFiles: 2, DownloadBytes: 2*mib + 11})
	ua.close()
}

// The page is loaded again in the middle of a download, which then goes on
// ("Reload during a transfer"). The user then cancels it, and downloads the rest
// later.
func TestEndToEndReloadAndCancel(t *testing.T) {
	const size, fast = 48 * mib, 12 * mib
	ua := newUserApp(t)
	ua.firstStart()
	other := newOtherDevice(ua.wholeApp)
	ua.hosts(other)

	dir := newFiles(t, map[string]int64{"filme.mp4": size, "nota.txt": 500, "minha.txt": 30, "Pasta/a.txt": 40})
	ua.drop(filepath.Join(dir, "minha.txt"), filepath.Join(dir, "Pasta"))
	other.pull("minha.txt", filepath.Join(dir, "minha.txt"))
	ua.readsSent("minha.txt", transfer.StateDelivered)
	ua.readsSent("Pasta", transfer.StateOffered)
	source := newPacedSource(t, filepath.Join(dir, "filme.mp4"), fast)
	film := other.addPaced(source)
	other.addFile(filepath.Join(dir, "nota.txt"))
	ua.tap(action("received", "nota.txt", text.ActionDownload))
	ua.readsReceived("nota.txt", transfer.StateDone)
	ua.tap(action("received", "filme.mp4", text.ActionDownload))
	other.untilSent(0, film.ID, fast)
	ua.readsReceived("filme.mp4", transfer.StateReceiving)

	before, share := ua.lists(), ua.share("received", "filme.mp4")
	if len(before["own"]) != 2 || len(before["received"]) != 2 || share <= 0 || share >= 1 {
		t.Fatalf("the page shows %+v with %v of the film", before, share)
	}
	from := other.mark()
	ua.loadAgain()
	ua.readsReceived("filme.mp4", transfer.StateReceiving)
	if after := ua.lists(); !reflect.DeepEqual(after, before) {
		t.Errorf("the page shows %+v after the reload, before it was %+v", after, before)
	}
	if after := ua.share("received", "filme.mp4"); after < share {
		t.Errorf("the bar went from %v to %v", share, after)
	}
	other.untilSent(from, film.ID, other.sent(film.ID)) // It goes on.
	if begun := source.begun(); len(begun) != 1 {
		t.Errorf("the reload began the transfer again: %d", begun)
	}

	from = other.mark()
	ua.tap(action("received", "filme.mp4", text.ActionCancel))
	ua.readsReceived("filme.mp4", transfer.StateAvailable)
	other.untilOwn(from, film.ID, transfer.StateOffered)
	kept := ua.keptBytes("filme.mp4")
	if kept < fast {
		t.Errorf("%d bytes are kept, want at least %d", kept, fast)
	}
	source.hurry()
	ua.tap(action("received", "filme.mp4", text.ActionDownload))
	ua.readsReceived("filme.mp4", transfer.StateDone)
	if begun := source.begun(); !slices.Equal(begun, []int64{0, kept}) {
		t.Errorf("the transfers began at %d, want 0 and %d", begun, kept)
	}
	wantSame(t, filepath.Join(ua.downloads(), "filme.mp4"), filepath.Join(dir, "filme.mp4"))
	wantFiles(t, ua.downloads(), "filme.mp4", "nota.txt")
	ua.readsTotals(config.TransferStats{UploadFiles: 1, UploadBytes: 30, DownloadFiles: 2, DownloadBytes: size + 500})
	ua.close()
}
