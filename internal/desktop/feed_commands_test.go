package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

// memFile is a file to send that is only in memory.
type memFile struct{ name, content string }

func (m memFile) Content() transfer.Content {
	return transfer.Content{Name: m.name, Size: int64(len(m.content)), MTime: 1, Head: strings.Repeat("0", 64)}
}

func (m memFile) Open(offset int64) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(m.content[offset:])), nil
}

// linkTo opens a link in memory between the current engine and one that offers
// files, and returns a function that ends it.
func (ft *feedTest) linkTo(files ...memFile) (unlink func()) {
	ft.Helper()
	peer := transfer.NewEngine(transfer.Config{DeviceID: "peer", Sink: newTestSink(ft.T), OnEvent: func(transfer.Event) {}})
	for _, file := range files {
		peer.AddSource(file)
	}
	var engine *transfer.Engine
	ft.wait(func() { engine = ft.engine })
	ctx, cancel := context.WithCancel(context.Background())
	a, b := newTestLinks()
	// Two engines that both wait for room in a link would never go on.
	a.control, b.control = make(chan []byte, 100+3*len(files)), make(chan []byte, 100+3*len(files))
	var serving sync.WaitGroup
	serving.Go(func() { _ = engine.Serve(ctx, a, nil) })
	serving.Go(func() { _ = peer.Serve(ctx, b, nil) })
	return func() {
		cancel()
		serving.Wait()
		peer.Close()
	}
}

// offered makes the peer offer files, and returns their identifiers when its link
// has ended. They can still be pulled and stopped.
func (ft *feedTest) offered(p *testPage, files ...memFile) (ids []string) {
	ft.Helper()
	unlink := ft.linkTo(files...)
	for range files {
		ids = append(ids, until[offerReceivedEvent](p, nil).ID)
	}
	unlink()
	return ids
}

func TestFeedItemCommands(t *testing.T) {
	stateOf := func(id string, state transfer.State) func(receivedStateEvent) bool {
		return func(e receivedStateEvent) bool { return e.ID == id && e.State == state }
	}

	t.Run("Text", func(t *testing.T) {
		p := startFeed(t, nil).attached()
		p.send(addTextCommand{Text: "Oi"})
		if e := p.next().(ownItemEvent); e.Kind != transfer.KindText || e.Text != "Oi" {
			t.Errorf("got %+v", e)
		}
		p.refuses(addTextCommand{Text: strings.Repeat("a", 20_000)}, reasonText)
		p.refuses(addTextCommand{Text: ""}, reasonText)
	})
	t.Run("Pull of a withdrawn item", func(t *testing.T) {
		ft := startFeed(t, nil)
		p := ft.attached()
		ids := ft.offered(p, memFile{"a.txt", "abc"})
		p.send(pullCommand{IDs: []string{"withdrawn", ids[0]}})
		p.want(received(ids[0], transfer.StatePulled))
		want(t, p.sync())
	})
	t.Run("Folder removed", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "fotos")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"a.jpg", "b.jpg"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		ft := startFeed(t, nil)
		p := ft.attached()
		ft.addFolder(dir)
		folder := p.next().(desktopFolderEvent)
		if folder.Name != "fotos" || folder.Removed {
			t.Errorf("got %+v", folder)
		}
		ids := map[string]bool{}
		for range 2 {
			item := until[ownItemEvent](p, nil)
			if item.AddedID != folder.AddedID {
				t.Errorf("got %+v", item)
			}
			ids[item.ID] = true
		}
		p.send(removeCommand{IDs: []string{"gone", folder.AddedID}})
		folder.Removed = true
		p.want(folder)
		for range 2 {
			delete(ids, p.next().(ownItemRemovedEvent).ID)
		}
		if len(ids) != 0 {
			t.Errorf("not removed: %v", ids)
		}
	})
	t.Run("One file removed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "a.txt")
		if err := os.WriteFile(path, []byte("a"), 0o600); err != nil {
			t.Fatal(err)
		}
		ft := startFeed(t, nil)
		p := ft.attached()
		ft.addFile(path)
		item := p.next().(ownItemEvent)
		p.send(removeCommand{IDs: []string{item.ID}})
		p.want(ownItemRemovedEvent{ID: item.ID, AddedID: item.AddedID})
	})
	t.Run("Folder of downloads cancelled", func(t *testing.T) {
		files := make([]memFile, 5000)
		for i := range files {
			files[i] = memFile{fmt.Sprintf("fotos/%d.jpg", i), "abc"}
		}
		ft := startFeed(t, nil)
		p := ft.attached()
		ids := ft.offered(p, files...)
		p.send(pullCommand{IDs: ids}, stopCommand{IDs: ids})
		for _, state := range []transfer.State{transfer.StatePulled, transfer.StateAvailable} {
			for _, id := range ids {
				if got := until[receivedStateEvent](p, nil); got.ID != id || got.State != state {
					t.Fatalf("got %+v, want %s of %s", got, state, id)
				}
			}
		}
	})
	t.Run("List cleaned up", func(t *testing.T) {
		ft := startFeed(t, func(ft *feedTest) { ft.state.settings.AutoDownload = true })
		p := ft.attached()
		unlink := ft.linkTo(memFile{"a.txt", "abc"})
		defer unlink()
		id := until[offerReceivedEvent](p, nil).ID
		until(p, stateOf(id, transfer.StateDone))
		p.send(dismissCommand{IDs: []string{id}})
		until(p, stateOf(id, transfer.StateDismissed))
		if seen := ft.attached().seen; hasItem(seen) {
			t.Errorf("a later page got\n%s", lines(t, seen))
		}
		if _, err := os.Stat(filepath.Join(ft.downloads, "a.txt")); err != nil {
			t.Error(err)
		}
	})
	t.Run("Automatic download switched on", func(t *testing.T) {
		ft := startFeed(t, nil)
		p := ft.attached()
		unlink := ft.linkTo(memFile{"a", "1"}, memFile{"b", "2"}, memFile{"c", "3"})
		defer unlink()
		var ids []string
		for range 3 {
			ids = append(ids, until[offerReceivedEvent](p, nil).ID)
		}
		p.send(setAutoDownloadCommand{On: true})
		p.want(settingsEvent{AutoDownload: true})
		for len(ids) > 0 {
			done := until(p, func(e receivedStateEvent) bool { return e.State == transfer.StateDone })
			ids = slices.DeleteFunc(ids, func(id string) bool { return id == done.ID })
		}
	})
}

// Scenarios "Interface after clearing" and "Slow disk".
func TestFeedClear(t *testing.T) {
	ft := startFeed(t, nil)
	dir := t.TempDir()
	files, err := transfer.NewFileSink(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { files.Close() })
	sink := slowSink{files, make(chan struct{}), make(chan struct{})}
	ft.wait(func() { // before the engine has been used
		ft.closeEngine()
		ft.cfg.sink = sink
		ft.state.settings.AutoDownload = true
		ft.startEngine()
	})
	p := ft.attached()
	unlink := ft.linkTo(memFile{"a.txt", "0123456789"})
	receive(t, "the final step", sink.finishing)
	unlink()
	ft.addFolder(t.TempDir())
	until[desktopFolderEvent](p, nil)

	settings := settingsEvent{AutoDownload: true}
	p.send(clearCommand{})
	until[resetEvent](p, nil)
	p.want(ft.cfg.info, pageValuesEvent{Values: map[string]string{}}, statsEvent{}, settings, resetEndEvent{})
	p.send(addTextCommand{Text: "Oi"})
	until[ownItemEvent](p, nil) // of the new engine

	close(sink.release)
	eventually(t, "stored file", func() (counted bool) {
		ft.wait(func() { counted = ft.state.stats.DownloadFiles == 1 })
		return counted
	})
	ft.pass(statsInterval)
	want(t, []feedMessage{until[statsEvent](p, nil)}, statsEvent{DownloadFiles: 1, DownloadBytes: 10})
	if data, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(data) != "0123456789" {
		t.Errorf("stored %q, %v", data, err)
	}
	ft.end()
	if got := ft.stored().TransferStats; got != (config.TransferStats{DownloadFiles: 1, DownloadBytes: 10}) {
		t.Errorf("totals = %+v", got)
	}
}

func TestFeedSessionCommands(t *testing.T) {
	t.Run("Command of the shared feed", func(t *testing.T) {
		p := startFeed(t, withSignaling(t)).attached()
		p.send(joinCommand{Code: "4821"})
		p.want(sessionStartedEvent{Role: signaling.RoleGuest, Code: "4821"})
		until[serverEvent](p, nil)
		p.want(joinFailedEvent{Reason: signaling.JoinInvalid},
			sessionEndedEvent{Outcome: rtc.OutcomeJoinFailed, Reason: signaling.JoinInvalid})
	})
	t.Run("Join while hosting", func(t *testing.T) {
		p := startFeed(t, withSignaling(t)).attached()
		p.send(hostCommand{})
		p.want(sessionStartedEvent{Role: signaling.RoleHost})
		until[codeEvent](p, nil)
		p.refuses(joinCommand{Code: "4821"}, reasonState)
		p.refuses(hostCommand{}, reasonState)
		p.refuses(clearCommand{}, reasonState)
		p.refuses(pickDownloadDirCommand{}, reasonState)
		p.refuses(resetDownloadDirCommand{}, reasonState)

		p.send(endCommand{}, endCommand{})
		p.want(sessionEndedEvent{Outcome: rtc.OutcomeEnded})
		p.send(endCommand{})
		want(t, p.sync())
		p.send(clearCommand{})
		if got := p.snapshot(); hasItem(got) {
			t.Errorf("after clear:\n%s", lines(t, got))
		}
		p.send(hostCommand{}) // at once, while the last session may still close
		p.want(sessionStartedEvent{Role: signaling.RoleHost})
		until[codeEvent](p, nil)
	})
	t.Run("End without a session", func(t *testing.T) {
		p := startFeed(t, nil).attached()
		p.send(endCommand{})
		want(t, p.sync())
	})
	t.Run("Session about to start", func(t *testing.T) {
		checks, checked := make(chan struct{}, 2), make(chan error)
		edit := withSignaling(t)
		p := startFeed(t, func(ft *feedTest) {
			edit(ft)
			ft.cfg.prepareDownloads = func(ctx context.Context) error {
				checks <- struct{}{}
				select {
				case err := <-checked:
					return err
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}).attached()
		p.send(hostCommand{})
		receive(t, "check of the folder", checks)
		p.refuses(hostCommand{}, reasonState)
		p.refuses(clearCommand{}, reasonState)
		p.send(endCommand{})
		want(t, p.sync())
		p.send(joinCommand{Code: "4821"})
		receive(t, "second check", checks)
		checked <- nil
		p.want(sessionStartedEvent{Role: signaling.RoleGuest, Code: "4821"})
	})
	t.Run("Download folder that cannot be used", func(t *testing.T) {
		results := make(chan error, 1)
		ft := startFeed(t, func(ft *feedTest) {
			ft.folderLimit = time.Second
			ft.cfg.prepareDownloads = func(ctx context.Context) error {
				select {
				case err := <-results:
					return err
				case <-ctx.Done(): // hangs
					return ctx.Err()
				}
			}
		})
		p := ft.attached()
		info := ft.cfg.info
		info.DownloadDirOK = false
		results <- errors.New("no such disk")
		p.send(hostCommand{})
		p.want(info, commandFailedEvent{Command: "host", Reason: reasonFolder})
		p.send(joinCommand{Code: "4821"})
		p.want(commandFailedEvent{Command: "join", Reason: reasonFolder})
		p.send(addTextCommand{Text: "Oi"})
		until[ownItemEvent](p, nil)
		results <- nil // the disk is back
		p.send(hostCommand{})
		p.want(ft.cfg.info, sessionStartedEvent{Role: signaling.RoleHost})
	})
}

func TestFeedSettings(t *testing.T) {
	ft := startFeed(t, nil)
	p := ft.attached()
	p.send(setAutoDownloadCommand{On: true}, setNameCommand{Name: "Ana"}, setPageValueCommand{Key: "firstRun", Value: "done"})
	p.want(settingsEvent{AutoDownload: true}, settingsEvent{AutoDownload: true, Name: "Ana"})
	want(t, p.sync())
	ft.end()

	// Scenario "Program restarted", and "Second start" of the page's values.
	again := startFeedIn(t, ft.configDir, ft.downloads, nil)
	p = again.open()
	p.want(resetEvent{}, again.cfg.info, pageValuesEvent{Values: map[string]string{"firstRun": "done"}}, statsEvent{},
		settingsEvent{AutoDownload: true, Name: "Ana"}, resetEndEvent{})
	p.send(setNameCommand{Name: " \t"})
	p.want(settingsEvent{AutoDownload: true})
	eventually(t, "empty name", func() bool { return again.stored().DeviceName == "" })
}

func TestFeedPageValues(t *testing.T) {
	ft := startFeed(t, nil)
	p := ft.attached()
	p.refuses(setPageValueCommand{Key: "k", Value: strings.Repeat("a", 2000)}, reasonInvalid)
	values := map[string]string{}
	for i := range config.MaxPageValues {
		key := fmt.Sprint("key", i)
		values[key] = "1"
		p.send(setPageValueCommand{Key: key, Value: "1"})
	}
	p.refuses(setPageValueCommand{Key: "one too many", Value: "1"}, reasonInvalid)
	p.send(setPageValueCommand{Key: "key0", Value: "2"})
	values["key0"] = "2"
	want(t, p.sync())
	want(t, ft.attached().seen[2:3], pageValuesEvent{Values: values})
	eventually(t, "stored values", func() bool { return reflect.DeepEqual(ft.stored().Desktop.PageValues, values) })
}

func TestFeedReminder(t *testing.T) {
	dir := t.TempDir()
	store := config.Open(config.Options{Dir: dir, Home: dir})
	if err := store.Update(func(cfg *config.Config) { cfg.Desktop.VisitCount = 25 }); err != nil {
		t.Fatal(err)
	}
	checkGoroutines(t)
	ft := startFeedIn(t, dir, t.TempDir(), nil)
	p := ft.attached()
	if !slices.Contains(p.seen, feedMessage(reminderEvent{})) {
		t.Fatal("no reminder")
	}
	p.send(closeReminderCommand{})
	want(t, p.sync())
	if slices.ContainsFunc(ft.attached().seen, func(m feedMessage) bool { return m == reminderEvent{} }) {
		t.Error("the reminder came again")
	}
	eventually(t, "closed reminder", func() bool { return !ft.stored().Desktop.ReminderDue() })
}

// Scenario "Due": the start that is counted now is the 25th.
func TestFeedCountStart(t *testing.T) {
	dir := t.TempDir()
	store := config.Open(config.Options{Dir: dir, Home: dir})
	if err := store.Update(func(cfg *config.Config) { cfg.Desktop.VisitCount = 23 }); err != nil {
		t.Fatal(err)
	}
	checkGoroutines(t)
	isDue := func(m feedMessage) bool { return m == reminderEvent{} }
	ft := startFeedIn(t, dir, t.TempDir(), nil)
	ft.countStart()
	p := ft.attached()
	if slices.ContainsFunc(p.seen, isDue) {
		t.Error("the reminder came at the 24th start")
	}
	ft.end()

	ft = startFeedIn(t, dir, t.TempDir(), nil)
	early := ft.attached()
	if slices.ContainsFunc(early.seen, isDue) {
		t.Error("the reminder came before the start was counted")
	}
	ft.countStart()
	early.want(reminderEvent{})
	if p = ft.attached(); !slices.ContainsFunc(p.seen, isDue) {
		t.Error("no reminder for a page that connects later")
	}
	p.send(closeReminderCommand{})
	want(t, p.sync())
	ft.end()
	if stored := ft.stored().Desktop; stored.VisitCount != 25 || stored.ReminderDue() {
		t.Errorf("stored = %+v", stored)
	}
}

func TestFeedDesktopCommands(t *testing.T) {
	calls := make(chan string, 10)
	record := func(call string) error { calls <- call; return nil }
	ft := startFeed(t, func(ft *feedTest) {
		ft.cfg.pickFiles = func(context.Context) error { return record("pickFiles") }
		ft.cfg.pickFolder = func(context.Context) error { return record("pickFolder") }
		ft.cfg.openDownloads = func(_ context.Context, dir string) error { return record("openDownloads " + dir) }
		ft.cfg.openLink = func(_ context.Context, link string) error { return record("openLink " + link) }
		ft.cfg.raise = func(context.Context) error { return record("raise") }
		ft.cfg.showInFolder = func(_ context.Context, dir, path string) error { return record("show " + dir + " " + path) }
		ft.cfg.dropped = func(_ context.Context, batch int64, count int) []int {
			_ = record(fmt.Sprint("dropped ", batch, " ", count))
			if batch == 3 {
				return nil
			}
			return []int{0, 2}
		}
	})
	ft.emit(offer("a"), transfer.ReceivedState{ID: "a", State: transfer.StateDone, SavedAs: "fotos/a.jpg"})
	p := ft.attached()
	for _, c := range []struct {
		command feedMessage
		call    string
	}{
		{pickFilesCommand{}, "pickFiles"},
		{pickFolderCommand{}, "pickFolder"},
		{openDownloadsCommand{}, "openDownloads " + ft.downloads},
		{openLinkCommand{URL: "https://example.com/"}, "openLink https://example.com/"},
		{raiseCommand{}, "raise"},
		{showInFolderCommand{ID: "a"}, "show " + ft.downloads + " " + filepath.Join(ft.downloads, "fotos", "a.jpg")},
		{droppedCommand{Batch: 3, Count: 2}, "dropped 3 2"},
		{droppedCommand{Batch: 4, Count: 3}, "dropped 4 3"},
	} {
		p.send(c.command)
		if got := receive(t, c.call, calls); got != c.call {
			t.Errorf("got %q, want %q", got, c.call)
		}
		if _, dialog := c.command.(pickFilesCommand); dialog {
			eventually(t, "closed dialog", func() bool {
				var open bool
				ft.wait(func() { open = ft.dialogOpen })
				return !open
			})
		}
	}
	p.want(dropResultEvent{Batch: 3, Refused: []int{}}, dropResultEvent{Batch: 4, Refused: []int{0, 2}})

	p.send(quitCommand{})
	receive(t, "quit", ft.quits)
	ft.end()
	p.want(quittingEvent{})
	p.wantClosed()
}

func TestFeedRefusedDesktopCommands(t *testing.T) {
	failed := func(command, reason string) feedMessage { return commandFailedEvent{Command: command, Reason: reason} }

	t.Run("Compromised page", func(t *testing.T) {
		p := startFeed(t, nil).attached() // whose showInFolder must not be called
		p.refuses(showInFolderCommand{ID: "/home/ana/.ssh/id_ed25519"}, reasonGone)
		p.refuses(openLinkCommand{URL: "file:///usr/bin/xterm"}, reasonInvalid)
	})
	t.Run("File that is not stored", func(t *testing.T) {
		ft := startFeed(t, nil)
		ft.emit(offer("a"), received("a", transfer.StateReceiving))
		ft.attached().refuses(showInFolderCommand{ID: "a"}, reasonGone)
	})
	t.Run("System", func(t *testing.T) {
		results := make(chan error, 1)
		ft := startFeed(t, func(ft *feedTest) {
			ft.jobLimit = time.Second
			action := func(context.Context) error { return <-results }
			ft.cfg.openDownloads = func(ctx context.Context, _ string) error {
				<-ctx.Done() // hangs
				return ctx.Err()
			}
			ft.cfg.showInFolder = func(ctx context.Context, _, _ string) error { return action(ctx) }
			ft.cfg.pickFolder, ft.cfg.pickDownloadDir = action, action
		})
		ft.emit(downloaded("a")...)
		p := ft.attached()
		p.send(openDownloadsCommand{})
		p.want(failed("openDownloads", reasonSystem))
		results <- fmt.Errorf("show: %w", fs.ErrNotExist)
		p.send(showInFolderCommand{ID: "a"})
		p.want(failed("showInFolder", reasonGone))
		results <- errors.New("no dialog")
		p.send(pickFolderCommand{})
		p.want(failed("pickFolder", reasonSystem))
		results <- fmt.Errorf("change: %w", errInSession)
		p.send(pickDownloadDirCommand{})
		p.want(failed("pickDownloadDir", reasonState))
	})
	t.Run("Drop before a reload", func(t *testing.T) {
		started, release, read := make(chan struct{}), make(chan struct{}), make(chan int64, 2)
		ft := startFeed(t, func(ft *feedTest) {
			ft.cfg.openLink = func(context.Context, string) error {
				close(started)
				<-release
				return nil
			}
			ft.cfg.dropped = func(_ context.Context, batch int64, _ int) []int { read <- batch; return nil }
		})
		const batch = 1_798_214_400_123 // milliseconds, as the page numbers them
		p := ft.attached()
		p.send(openLinkCommand{URL: "https://example.com/"}, droppedCommand{Batch: batch, Count: 1})
		receive(t, "slow job", started)
		want(t, p.sync())
		p = ft.attached()
		p.send(droppedCommand{Batch: batch + 1, Count: 1})
		want(t, p.sync())
		close(release)
		p.want(dropResultEvent{Batch: batch + 1, Refused: []int{}})
		if got := receive(t, "batch", read); got != batch+1 {
			t.Errorf("batch %d was read", got)
		}
	})
	t.Run("Commands from before an interruption", func(t *testing.T) {
		ft := startFeed(t, nil)
		p := ft.attached()
		ids := ft.offered(p, memFile{"a.txt", "abc"})
		p.send(clearCommand{})
		until[resetEndEvent](p, nil)
		p = ft.attached()
		p.send(pullCommand{IDs: ids}, stopCommand{IDs: ids}, dismissCommand{IDs: ids}, removeCommand{IDs: ids}, endCommand{})
		want(t, p.sync())
		p.refuses(showInFolderCommand{ID: ids[0]}, reasonGone)
		p.sendText(`{"type":"save","ids":["` + ids[0] + `"]}`)
		want(t, p.sync(), failed("save", reasonInvalid))
	})
	t.Run("Answer after a reload", func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		ft := startFeed(t, func(ft *feedTest) {
			ft.cfg.dropped = func(context.Context, int64, int) []int {
				close(started)
				<-release
				return []int{0}
			}
			ft.cfg.openLink = func(context.Context, string) error { return errors.New("no program") }
		})
		ft.attached().send(droppedCommand{Batch: 1, Count: 1})
		receive(t, "drop", started)
		p := ft.attached()
		close(release)
		p.send(openLinkCommand{URL: "https://example.com/"})
		p.want(failed("openLink", reasonSystem)) // and no dropResult before it
	})
}
