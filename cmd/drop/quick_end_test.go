package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"drop/internal/text"
	"drop/internal/tui"
)

// endCase is a run of quick mode that is given batches of events, without the
// loop around them.
type endCase struct {
	name    string
	files   []string
	folders []string
	// batches hold an OffersEndedEvent only where its place matters. Without
	// one, each batch in which a link opens is taken to end with it.
	batches [][]tui.Event
	// done says whether the last batch ends the program, and no earlier one may.
	done bool
	// err is the error of the end, or "" for exit code 0.
	err string
	// lines are printed among others.
	lines []string
}

func (c endCase) run(t *testing.T) {
	t.Helper()
	r := newRig(t, options{quick: true, host: true, files: c.files, folders: c.folders})
	q := newQuick(r.launch, r.deps)
	q.session = r.fakes.New(r.launch.downloadDir, func(tui.Event) {})
	q.addPaths()
	placed := slices.Contains(slices.Concat(c.batches...), tui.Event(tui.OffersEndedEvent{}))
	for i, batch := range c.batches {
		if !placed && slices.ContainsFunc(batch, func(e tui.Event) bool {
			link, ok := e.(tui.LinkStateEvent)
			return ok && link.State == tui.LinkConnected
		}) {
			batch = slices.Concat(batch, []tui.Event{tui.OffersEndedEvent{}})
		}
		done, err := q.handle(batch)
		if last := i == len(c.batches)-1; done != (last && c.done) {
			t.Fatalf("batch %d: done = %v; stdout %q, stderr %q", i, done, r.stdout, r.stderr)
		}
		got := ""
		if err != nil {
			got = err.Error()
		}
		if done && got != c.err {
			t.Errorf("error = %q, want %q", got, c.err)
		}
	}
	printed := r.stdout.String() + r.stderr.String()
	for _, line := range c.lines {
		if !strings.Contains(printed, line+"\n") {
			t.Errorf("no line %q in %q", line, printed)
		}
	}
}

// from is a link to the device with this identifier.
func from(device, kind string) tui.LinkStateEvent {
	return tui.LinkStateEvent{State: tui.LinkConnected, DeviceID: device, PeerName: device, Peer: kind}
}

func batch(events ...tui.Event) []tui.Event { return events }

var (
	oneFile  = []string{"a.txt"}
	photos   = []string{"photos"}
	peer     = connected("Celular", "new")
	offerA   = ownItem("1", "added1", "a.txt", 5)
	sending  = batch(peer, offerA, ownState("1", tui.OwnSending))
	delivery = batch(ownState("1", tui.OwnSent), ownState("1", tui.OwnDelivered))
	// incoming is a download at its middle.
	incoming = batch(offer("9", "b.bin", 10), received("9", tui.ReceivedPulled), received("9", tui.ReceivedReceiving),
		tui.ProgressEvent{ID: "9", Bytes: 5, Size: 10})
	arrived = batch(done("9", "b.bin"))
	// lost is what the engine reports of a running download when the link drops.
	lost = batch(linkState(tui.LinkReconnecting), received("9", tui.ReceivedInterrupted))
	// endedDownload is what it reports of that download when the session ends.
	endedDownload = receivedFailed("9", "sessionEnded")
)

const (
	oneUndelivered = "1 arquivo não foi entregue"
	oneFailed      = "1 download falhou"
	sessionReason  = "Falha ao baixar b.bin: a sessão terminou antes do fim"
)

func TestQuickCompletion(t *testing.T) {
	for _, c := range []endCase{
		{
			name: "file delivered", files: oneFile,
			batches: [][]tui.Event{sending, delivery}, done: true,
		},
		{
			name: "scenario Download still running", files: oneFile,
			batches: [][]tui.Event{sending, incoming, delivery, arrived}, done: true,
		},
		{
			name: "offers of the peer still to come", files: oneFile,
			batches: [][]tui.Event{sending, delivery, incoming, batch(tui.OffersEndedEvent{}), arrived}, done: true,
		},
		{
			name: "nothing among the first offers", files: oneFile,
			batches: [][]tui.Event{sending, delivery, batch(tui.OffersEndedEvent{})}, done: true,
		},
		{
			name: "link lost before the first offers ended", files: oneFile,
			batches: [][]tui.Event{
				batch(peer, offerA, tui.OffersEndedEvent{}), batch(linkState(tui.LinkReconnecting)),
				batch(connected("Celular", "returned")), delivery, batch(linkState(tui.LinkReconnecting)),
			},
			done: true,
		},
		{
			name: "scenario Folder and file", files: oneFile, folders: photos,
			batches: [][]tui.Event{sending, delivery, batch(
				ownItem("2", "added2", "photos/x.jpg", 1), ownState("2", tui.OwnDelivered),
			)},
		},
		{
			name:    "no paths",
			batches: [][]tui.Event{batch(peer), incoming, arrived},
		},
		{
			name: "scenario Peer has not downloaded yet", files: oneFile,
			batches: [][]tui.Event{batch(peer, offerA), sending[2:], batch(ownState("1", tui.OwnOffered))},
		},
		{
			name: "scenario Peer declines", files: oneFile,
			batches: [][]tui.Event{batch(peer, offerA), batch(ownState("1", tui.OwnDeclined))},
			done:    true, err: oneUndelivered, lines: []string{"Recusado: a.txt"},
		},
		{
			name: "scenario Peer has no space left", files: oneFile,
			batches: [][]tui.Event{sending, batch(ownFailed("1", "space"))},
			done:    true, err: oneUndelivered,
			lines: []string{"Falha ao enviar a.txt: não há espaço suficiente no disco"},
		},
		{
			name: "scenario In use by another Drop at the peer", files: oneFile,
			batches: [][]tui.Event{sending, batch(ownFailed("1", "inUse"))},
			done:    true, err: oneUndelivered,
			lines: []string{"Falha ao enviar a.txt: o arquivo está em uso por outro Drop"},
		},
		{
			name: "scenario File cannot be read", files: oneFile,
			batches: [][]tui.Event{batch(peer), batch(
				tui.AddedProblemEvent{AddedID: "added1", Path: "/x/a.txt", Reason: "read"},
			)},
			done: true, err: oneUndelivered, lines: []string{"Não foi possível ler /x/a.txt"},
		},
		{
			name: "name too long", files: oneFile,
			batches: [][]tui.Event{batch(peer), batch(
				tui.AddedProblemEvent{AddedID: "added1", Path: "/x/a.txt", Reason: "name"},
			)},
			done: true, err: oneUndelivered,
		},
		{
			name: "file deleted after its offer", files: oneFile,
			batches: [][]tui.Event{
				batch(peer, offerA),
				batch(tui.OwnItemRemovedEvent{ID: "1", AddedID: "added1"}),
				batch(tui.AddedProblemEvent{AddedID: "added1", Path: "/x/a.txt", Reason: "read"}),
			},
			done: true, err: oneUndelivered,
		},
		{
			name: "file changed and then deleted", files: oneFile,
			batches: [][]tui.Event{
				sending,
				batch(ownFailed("1", "changed"), tui.OwnItemRemovedEvent{ID: "1", AddedID: "added1"}),
				batch(tui.AddedProblemEvent{AddedID: "added1", Path: "/x/a.txt", Reason: "read"}),
			},
			done: true, err: oneUndelivered,
		},
		{
			// It arrives with the delivery, before the program has ended.
			name: "delivered file pulled again", files: oneFile,
			batches: [][]tui.Event{
				sending, slices.Concat(delivery, batch(ownState("1", tui.OwnQueued))),
				batch(ownState("1", tui.OwnSending)), delivery,
			},
			done: true,
		},
		{
			name: "second file without a result", files: []string{"a.txt", "c.txt"},
			batches: [][]tui.Event{sending, delivery},
		},
		{
			name: "a changed file counts with its new version", files: oneFile,
			batches: [][]tui.Event{
				sending,
				batch(ownFailed("1", "changed"), tui.OwnItemRemovedEvent{ID: "1", AddedID: "added1"}),
				batch(ownItem("2", "added1", "a.txt", 8), ownState("2", tui.OwnSending)),
				batch(ownState("2", tui.OwnDelivered)),
			},
			done:  true,
			lines: []string{"Falha ao enviar a.txt: o arquivo mudou durante o envio", "Entregue: a.txt"},
		},
		{
			name: "a new peer gets the files again", files: []string{"a.txt", "c.txt"},
			batches: [][]tui.Event{
				batch(peer, offerA, ownItem("2", "added2", "c.txt", 1), ownState("1", tui.OwnDelivered)),
				batch(linkState(tui.LinkReconnecting), connected("Outro", "new"), ownState("1", tui.OwnOffered)),
				batch(ownState("2", tui.OwnDelivered)),
			},
		},
		{
			name: "offer withdrawn", files: oneFile,
			batches: [][]tui.Event{
				batch(peer, offerA, offer("9", "b.bin", 10)),
				batch(ownState("1", tui.OwnDelivered), tui.OfferRemovedEvent{ID: "9"}),
			},
			done: true, err: oneFailed,
			lines: []string{"Falha ao baixar b.bin: " + text.NoLongerOffered},
		},
	} {
		t.Run(c.name, c.run)
	}
}

func TestQuickInterruptedDownloads(t *testing.T) {
	for _, c := range []endCase{
		{
			name: "scenario Loss after the own files were delivered", files: oneFile,
			batches: [][]tui.Event{
				sending, incoming, lost, delivery,
				batch(connected("Celular", "returned"), offer("9", "b.bin", 10)),
				batch(received("9", tui.ReceivedPulled)),
				arrived,
			},
			done: true,
		},
		{
			name: "another device takes over", files: oneFile,
			batches: [][]tui.Event{
				batch(from("x", "new"), offerA), incoming, lost,
				batch(from("y", "new")),
				batch(ownState("1", tui.OwnSending)), delivery,
			},
			done: true, err: oneFailed,
			lines: []string{"Falha ao baixar b.bin: " + text.NoLongerOffered},
		},
		{
			// The engine offers the file again right after it reports the link.
			name: "another device takes over after a delivery", files: oneFile,
			batches: [][]tui.Event{
				batch(from("x", "new"), offerA, tui.OffersEndedEvent{}), incoming, delivery, lost,
				batch(from("y", "new")),
				batch(ownState("1", tui.OwnOffered)), batch(tui.OffersEndedEvent{}), delivery,
			},
			done: true, err: oneFailed,
		},
		{
			// It has the file of this side already, so only the download is left.
			name: "the first device returns after a delivery", files: oneFile,
			batches: [][]tui.Event{
				batch(from("x", "new"), offerA, tui.OffersEndedEvent{}), incoming, delivery, lost,
				batch(from("y", "new"), ownState("1", tui.OwnOffered)), batch(linkState(tui.LinkReconnecting)),
				batch(from("x", "returned"), ownState("1", tui.OwnDelivered)),
				batch(received("9", tui.ReceivedPulled)), batch(tui.OffersEndedEvent{}), arrived,
			},
			done: true,
		},
		{
			name: "the first device returns", files: oneFile,
			batches: [][]tui.Event{
				batch(from("x", "new"), offerA), incoming, lost,
				batch(from("y", "new")), batch(linkState(tui.LinkReconnecting)),
				batch(from("x", "returned"), received("9", tui.ReceivedPulled)),
				delivery, arrived,
			},
			done: true,
		},
		{
			name: "failed download offered again", files: oneFile,
			batches: [][]tui.Event{
				sending, incoming, batch(receivedFailed("9", "space")),
				batch(linkState(tui.LinkReconnecting), connected("Celular", "returned"), offer("9", "b.bin", 10)),
				delivery,
			},
			done: true, err: oneFailed,
		},
		{
			name: "failed download pulled again", files: oneFile,
			batches: [][]tui.Event{
				sending, incoming, batch(receivedFailed("9", "sessionEnded")),
				batch(connected("Celular", "returned"), offer("9", "b.bin", 10), received("9", tui.ReceivedPulled)),
				delivery, arrived,
			},
			done: true,
		},
		{
			name: "offered again under another ID", files: oneFile,
			batches: [][]tui.Event{
				sending, incoming, lost, delivery,
				batch(connected("Celular", "restarted"), tui.OfferReceivedEvent{
					ID: "10", Kind: tui.KindFile, Name: "b.bin", Size: 10, Replaces: "9",
				}),
				batch(ownState("1", tui.OwnOffered)), delivery, // The peer still has the file.
				batch(done("10", "b.bin")),
			},
			done: true,
		},
		{
			name: "scenario Peer does not return", files: oneFile,
			batches: [][]tui.Event{sending, delivery[:1], incoming, lost, batch(endedDownload, ended(tui.OutcomeLost))},
			done:    true, err: text.SessionEnded("lost"), lines: []string{sessionReason},
		},
		{
			name:    "session ended without a state of the download",
			batches: [][]tui.Event{batch(peer), incoming, lost, batch(ended(tui.OutcomeEnded))},
			done:    true, err: oneFailed, lines: []string{sessionReason},
		},
		{
			name: "scenario File no longer offered", files: oneFile,
			batches: [][]tui.Event{
				sending, incoming, lost, delivery,
				batch(connected("Celular", "returned")),
				batch(tui.OfferRemovedEvent{ID: "9"}),
			},
			done: true, err: oneFailed,
			lines: []string{"Falha ao baixar b.bin: " + text.NoLongerOffered},
		},
		{
			name: "failed and received later",
			batches: [][]tui.Event{
				batch(peer), incoming,
				batch(receivedFailed("9", "changed"), tui.OfferRemovedEvent{ID: "9"}),
				batch(offer("10", "b.bin", 12), done("10", "b.bin")),
				batch(ended(tui.OutcomeEnded)),
			},
			done: true,
		},
		{
			name: "withdrawn and offered again",
			batches: [][]tui.Event{
				batch(peer), incoming,
				batch(tui.OfferRemovedEvent{ID: "9"}),
				batch(offer("10", "b.bin", 12), done("10", "b.bin"), ended(tui.OutcomeEnded)),
			},
			done: true,
		},
	} {
		t.Run(c.name, c.run)
	}
}

func TestQuickExitCodes(t *testing.T) {
	declined := batch(
		ownItem("1", "added1", "photos/x.jpg", 1), ownItem("2", "added1", "photos/y.jpg", 1),
		ownState("1", tui.OwnDeclined), ownState("2", tui.OwnDelivered),
	)
	for _, c := range []endCase{
		{
			name: "scenario Peer leaves before the end", files: oneFile,
			batches: [][]tui.Event{sending, batch(ownState("1", tui.OwnOffered), ended(tui.OutcomeEnded))},
			done:    true, err: oneUndelivered, lines: []string{endedLine},
		},
		{
			name: "scenario Declined file in a folder", folders: photos,
			batches: [][]tui.Event{batch(peer), declined, batch(ended(tui.OutcomeEnded))},
			done:    true, err: oneUndelivered,
		},
		{
			name: "scenario Failed download",
			batches: [][]tui.Event{
				batch(peer), incoming, batch(receivedFailed("9", "space")), batch(ended(tui.OutcomeEnded)),
			},
			done: true, err: oneFailed,
			lines: []string{"Falha ao baixar b.bin: não há espaço suficiente no disco"},
		},
		{
			name:    "scenario Quick receiver",
			batches: [][]tui.Event{batch(peer), incoming, arrived, batch(ended(tui.OutcomeEnded))},
			done:    true,
		},
		{
			name: "both directions fail", folders: photos,
			batches: [][]tui.Event{
				batch(peer), declined, incoming, batch(endedDownload, ended(tui.OutcomeEnded)),
			},
			done: true, err: oneUndelivered + "; " + oneFailed,
		},
		{
			name: "files never offered", files: []string{"a.txt", "c.txt"},
			batches: [][]tui.Event{batch(ended(tui.OutcomeEnded))},
			done:    true, err: "2 arquivos não foram entregues",
		},
		{
			name: "file of a folder renamed before delivery", folders: photos,
			batches: [][]tui.Event{
				batch(peer, ownItem("1", "added1", "photos/x.jpg", 1)),
				batch(tui.OwnItemRemovedEvent{ID: "1", AddedID: "added1"}, ownItem("2", "added1", "photos/y.jpg", 1)),
				batch(ownState("2", tui.OwnDelivered), ended(tui.OutcomeEnded)),
			},
			done: true,
		},
		{
			name: "file of a folder deleted after a failure", folders: photos,
			batches: [][]tui.Event{
				batch(peer, ownItem("1", "added1", "photos/x.jpg", 1), ownFailed("1", "space")),
				batch(tui.OwnItemRemovedEvent{ID: "1", AddedID: "added1"}, ended(tui.OutcomeEnded)),
			},
			done: true,
		},
		{
			name: "folder that is polled", folders: photos,
			batches: [][]tui.Event{
				batch(peer, tui.AddedProblemEvent{AddedID: "added1", Path: "/p/photos", Reason: "watch"}),
				batch(ended(tui.OutcomeEnded)),
			},
			done: true,
		},
	} {
		t.Run(c.name, c.run)
	}
}

// TestQuickOutcomes covers every outcome of a session in design.md D3, with
// nothing that failed. It goes through the whole loop.
func TestQuickOutcomes(t *testing.T) {
	link := newRig(t, options{}).launch.server.DownloadLink(runtime.GOOS)
	for _, tt := range []struct {
		name  string
		event tui.SessionEndedEvent
		// err is the error of the end, or "" for exit code 0.
		err string
	}{
		{"ended", ended(tui.OutcomeEnded), ""},
		{
			"lost before any link", ended(tui.OutcomeLost),
			"O código deixou de valer antes de os dispositivos se conectarem. Peça um código novo.",
		},
		{"unreachable", ended(tui.OutcomeUnreachable), text.SessionEnded("unreachable")},
		{
			"scenario Quick mode, busy host",
			tui.SessionEndedEvent{Outcome: tui.OutcomeJoinFailed, Reason: "busy"},
			text.JoinFailed("busy", 0),
		},
		{
			"too many attempts",
			tui.SessionEndedEvent{Outcome: tui.OutcomeJoinFailed, Reason: "rateLimited", RetryAfter: 60},
			"Muitas tentativas. Aguarde 60 segundos.",
		},
		{"scenario Another copy took over", ended(tui.OutcomeReplaced), text.SessionEnded("replaced")},
		{
			"scenario Guest is older",
			tui.SessionEndedEvent{Outcome: tui.OutcomeUpdateNeeded, PeerVersion: 1000},
			text.UpdateThis(link),
		},
		{
			"host is older",
			tui.SessionEndedEvent{Outcome: tui.OutcomeUpdateNeeded, PeerVersion: 1},
			text.UpdatePeer,
		},
		{"no free code", ended(tui.OutcomeNoCode), text.SessionEnded("noCode")},
		{"server unreachable", ended(tui.OutcomeServerUnreachable), text.SessionEnded("serverUnreachable")},
		{"client not supported", ended(tui.OutcomeServerUnsupported), text.Unsupported(link)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, options{quick: true, code: "4821"})
			err := r.run(t, tt.event)
			switch {
			case tt.err == "" && err != nil:
				t.Errorf("error = %v", err)
			case tt.err == "":
				r.checkOutput(t, []string{endedLine}, nil)
			case err == nil || err.Error() != tt.err:
				t.Errorf("error = %v, want %q", err, tt.err)
			default:
				// run prints the erro: line.
				r.checkOutput(t, nil, nil)
			}
		})
	}
}

// TestQuickThroughRun checks the exit code and the erro: line of the program.
func TestQuickThroughRun(t *testing.T) {
	for _, tt := range []struct {
		name     string
		args     string
		events   []tui.Event
		code     int
		lastLine string
	}{
		{"delivered", "--quick --host a.txt", slices.Concat(sending, batch(tui.OffersEndedEvent{}), delivery), 0, ""},
		{"replaced", "--quick --host", batch(ended(tui.OutcomeReplaced)), 1, erro(text.SessionEnded("replaced"))},
		{"scenario Host never returns", "--quick --code 4821", batch(peer, ended(tui.OutcomeLost)), 1, erro(text.SessionEnded("lost"))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, options{})
			r.script = tt.events
			h := newHarness(t)
			h.deps.quick = func(ctx context.Context, l launch) error { return quickMode(ctx, l, r.deps.newSession) }
			if code := h.run(line(tt.args)...); code != tt.code {
				t.Errorf("exit code = %d, want %d", code, tt.code)
			}
			if got := h.stderr.String(); got != tt.lastLine {
				t.Errorf("stderr = %q, want %q", got, tt.lastLine)
			}
		})
	}
}

// TestQuickFolderFileReadLater: the problem names a path and the item a name,
// and both stand for the same file.
func TestQuickFolderFileReadLater(t *testing.T) {
	// The engine reports paths that lead through no symbolic link, and names
	// that begin with the name of the added folder.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(dir, "real"), filepath.Join(dir, "photos")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symbolic links:", err)
	}
	for _, c := range []struct{ name, added, root, base string }{
		{"folder", real, real, "real"},
		{"symbolic link to a folder", link, real, "photos"},
	} {
		problem := tui.AddedProblemEvent{AddedID: "added1", Path: filepath.Join(c.root, "sub", "x.jpg"), Reason: "read"}
		t.Run(c.name+", never read", endCase{
			folders: []string{c.added},
			batches: [][]tui.Event{batch(peer, problem), batch(ended(tui.OutcomeEnded))},
			done:    true, err: oneUndelivered,
		}.run)
		t.Run(c.name+", delivered later", endCase{
			folders: []string{c.added},
			batches: [][]tui.Event{
				batch(peer, problem),
				batch(ownItem("1", "added1", c.base+"/sub/x.jpg", 1), ownState("1", tui.OwnDelivered)),
				batch(ended(tui.OutcomeEnded)),
			},
			done: true,
		}.run)
	}
}
