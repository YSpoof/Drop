package main

import (
	"bytes"
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"drop/internal/build"
	"drop/internal/config"
	"drop/internal/text"
	"drop/internal/tui"
)

// output is a stream that a test reads while quick mode writes to it.
type output struct {
	mu      sync.Mutex
	buffer  bytes.Buffer
	written chan struct{} // holds a value after a write
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	select {
	case o.written <- struct{}{}:
	default:
	}
	return o.buffer.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buffer.String()
}

// waitFor returns once the stream holds substring.
func (o *output) waitFor(t *testing.T, substring string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !strings.Contains(o.String(), substring) {
		select {
		case <-o.written:
		case <-deadline:
			t.Fatalf("no %q in %q", substring, o.String())
		}
	}
}

// rig is what one run of quick mode in a test works with.
type rig struct {
	launch         launch
	deps           quickDeps
	stdout, stderr *output
	fakes          tui.FakeSessions
	// created receives the session of the run.
	created chan *tui.FakeSession
	// script is emitted by the session as soon as it exists, so it reaches
	// quick mode as one batch.
	script []tui.Event
}

func newRig(t *testing.T, opts options) *rig {
	t.Helper()
	server, err := config.ParseServer(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	store := config.Open(config.Options{
		Dir:       t.TempDir(),
		Home:      t.TempDir(),
		Getenv:    func(string) string { return "" },
		Hostname:  func() (string, error) { return "host", nil },
		AfterFunc: func(time.Duration, func()) {},
	})
	r := &rig{
		stdout:  &output{written: make(chan struct{}, 1)},
		stderr:  &output{written: make(chan struct{}, 1)},
		created: make(chan *tui.FakeSession, 1),
	}
	r.launch = launch{
		options: opts, store: store, server: server,
		downloadDir: t.TempDir(), stdin: strings.NewReader(""), stdout: r.stdout, stderr: r.stderr,
	}
	r.deps = quickDeps{
		newSession: func(dir string, emit func(tui.Event)) tui.Session {
			s := r.fakes.New(dir, emit).(*tui.FakeSession)
			s.Emit(r.script...)
			r.created <- s
			return s
		},
		copy:       func(context.Context, string) error { return nil },
		isTerminal: func(any) bool { return false },
	}
	return r
}

// run runs quick mode over a session that reports these events. They have to
// end it.
func (r *rig) run(t *testing.T, script ...tui.Event) error {
	t.Helper()
	r.script = script
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := runQuick(ctx, r.launch, r.deps)
	if ctx.Err() != nil {
		t.Fatalf("quick mode did not end; stdout %q, stderr %q", r.stdout, r.stderr)
	}
	return err
}

func (r *rig) checkOutput(t *testing.T, stdout, stderr []string) {
	t.Helper()
	for _, stream := range []struct {
		name  string
		got   string
		lines []string
	}{{"stdout", r.stdout.String(), stdout}, {"stderr", r.stderr.String(), stderr}} {
		want := ""
		for _, line := range stream.lines {
			want += line + "\n"
		}
		if stream.got != want {
			t.Errorf("%s = %q, want %q", stream.name, stream.got, want)
		}
	}
}

func (r *rig) checkCalls(t *testing.T, want ...string) {
	t.Helper()
	if got := r.fakes.Last().Calls(); !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

// Events as the engine reports them.

func connected(peer, kind string) tui.LinkStateEvent {
	return tui.LinkStateEvent{State: tui.LinkConnected, PeerName: peer, Peer: kind}
}

func linkState(state string) tui.LinkStateEvent { return tui.LinkStateEvent{State: state} }

func ownItem(id, addedID, name string, size int64) tui.OwnItemEvent {
	return tui.OwnItemEvent{ID: id, AddedID: addedID, Kind: tui.KindFile, Name: name, Size: size}
}

func ownState(id, state string) tui.OwnStateEvent { return tui.OwnStateEvent{ID: id, State: state} }

func ownFailed(id, reason string) tui.OwnStateEvent {
	return tui.OwnStateEvent{ID: id, State: tui.OwnFailed, Reason: reason}
}

func offer(id, name string, size int64) tui.OfferReceivedEvent {
	return tui.OfferReceivedEvent{ID: id, Kind: tui.KindFile, Name: name, Size: size}
}

func received(id, state string) tui.ReceivedStateEvent {
	return tui.ReceivedStateEvent{ID: id, State: state}
}

func done(id, savedAs string) tui.ReceivedStateEvent {
	return tui.ReceivedStateEvent{ID: id, State: tui.ReceivedDone, SavedAs: savedAs}
}

func receivedFailed(id, reason string) tui.ReceivedStateEvent {
	return tui.ReceivedStateEvent{ID: id, State: tui.ReceivedFailed, Reason: reason}
}

func ended(outcome string) tui.SessionEndedEvent { return tui.SessionEndedEvent{Outcome: outcome} }

const endedLine = "O outro dispositivo encerrou a sessão."

func TestQuickHostOutput(t *testing.T) {
	file := filepath.Join("dir", "a.txt")
	r := newRig(t, options{quick: true, host: true, files: []string{file}})
	err := r.run(t,
		tui.ServerEvent{Connected: true, ClientVersion: build.ClientVersion},
		tui.CodeEvent{Code: "4821"},
		linkState(tui.LinkConnecting),
		connected("Celular", "new"),
		tui.OffersEndedEvent{},
		ownItem("1", "added1", "a.txt", 5),
		ownState("1", tui.OwnQueued),
		ownState("1", tui.OwnSending),
		tui.ProgressEvent{ID: "1", Own: true, Bytes: 5, Size: 5},
		ownState("1", tui.OwnSent),
		ownState("1", tui.OwnDelivered),
	)
	if err != nil {
		t.Errorf("error = %v", err)
	}
	r.checkOutput(t, []string{
		"Código: 4821",
		"Link: https://drop.lzart.com.br/?c=4821",
		"Conectando…",
		"Conectado a Celular",
		"Enviando: a.txt",
		"Entregue: a.txt",
	}, nil)
	// The files are offered before the link opens.
	r.checkCalls(t, "autoDownload true", "addFile "+file, "host", "end")
}

func TestQuickDownloads(t *testing.T) {
	r := newRig(t, options{quick: true, code: "4821"})
	err := r.run(t,
		connected("Celular", "new"),
		offer("1", "photos/a.jpg", 2048),
		received("1", tui.ReceivedPulled),
		received("1", tui.ReceivedReceiving),
		done("1", "photos/a (1).jpg"),
		tui.OfferReceivedEvent{ID: "2", Kind: tui.KindText, Text: "linha 1\r\n\tlinha 2"},
		done("2", ""),
		// Already in the folder.
		offer("3", "b.txt", 7),
		done("3", "b.txt"),
		// The peer comes back and offers everything again.
		linkState(tui.LinkReconnecting),
		connected("Celular", "returned"),
		offer("1", "photos/a.jpg", 2048),
		done("1", "photos/a (1).jpg"),
		ended(tui.OutcomeEnded),
	)
	if err != nil {
		t.Errorf("error = %v", err)
	}
	r.checkOutput(t, []string{
		"Conectado a Celular",
		"Recebido: photos/a (1).jpg (2,0 KB)",
		"Texto de Celular:",
		"linha 1",
		" linha 2",
		"Recebido: b.txt (7 B)",
		"Conexão perdida. Reconectando…",
		"Conexão restabelecida.",
		endedLine,
	}, nil)
	r.checkCalls(t, "autoDownload true", "join 4821", "end")
}

func TestQuickFailuresAndConnectionChanges(t *testing.T) {
	folder := filepath.Join("dir", "photos")
	r := newRig(t, options{quick: true, host: true, folders: []string{folder}})
	r.run(t,
		linkState(tui.LinkConnecting),
		tui.LinkStateEvent{State: tui.LinkConnecting, Reason: "away"},
		tui.ServerEvent{Connected: true},
		tui.CodeEvent{Code: "4821"},
		tui.ServerEvent{},
		tui.ServerEvent{},
		tui.ServerEvent{Connected: true},
		tui.CodeEvent{Code: "4821"},
		tui.CodeEvent{Code: "0042"},
		tui.LinkStateEvent{State: tui.LinkWaiting, Reason: "unreachable"},
		tui.LinkStateEvent{State: tui.LinkWaiting, Reason: "updateNeeded", PeerVersion: 1},
		connected("Celular", "new"),
		tui.ServerEvent{}, // the link says what is lost from here on
		linkState(tui.LinkReconnecting),
		linkState(tui.LinkConnecting),
		linkState(tui.LinkReconnecting),
		connected("Outro", "new"),
		ownItem("1", "added1", "photos/x.jpg", 1),
		ownItem("2", "added1", "photos/y.jpg", 1),
		ownState("1", tui.OwnSending),
		ownFailed("1", "space"),
		ownState("2", tui.OwnDeclined),
		tui.AddedProblemEvent{AddedID: "added1", Path: "photos/z.jpg", Reason: "read"},
		tui.AddedProblemEvent{AddedID: "added1", Path: "photos/sub", Reason: "watch"},
		offer("1", "a.bin", 1),
		received("1", tui.ReceivedPulled),
		receivedFailed("1", "inUse"),
		tui.LinkStateEvent{State: tui.LinkWaiting, Reason: "left"},
		ended(tui.OutcomeEnded),
	)
	r.checkOutput(t, []string{
		"Observando a pasta " + folder,
		"Conectando…",
		text.HostAway, // scenario "Host returns"
		"Código: 4821",
		"Link: https://drop.lzart.com.br/?c=4821",
		"Sem conexão com o servidor. Reconectando…",
		"Conexão restabelecida.",
		"Código: 0042",
		"Link: https://drop.lzart.com.br/?c=0042",
		"Conectado a Celular",
		"Conexão perdida. Reconectando…",
		"Conectado a Outro",
		"Enviando: photos/x.jpg",
		"Recusado: photos/y.jpg",
		"O outro dispositivo saiu.",
		endedLine,
	}, []string{
		"A conexão com o outro dispositivo falhou.",
		"O outro dispositivo precisa atualizar o Drop.",
		"Falha ao enviar photos/x.jpg: não há espaço suficiente no disco",
		"Não foi possível ler photos/z.jpg",
		text.AddedProblem("watch", "photos/sub"),
		"Falha ao baixar a.bin: o arquivo está em uso por outro Drop",
	})
}

func TestQuickUpdateNotice(t *testing.T) {
	link := "https://drop.lzart.com.br/downloads/Drop-cli-linux_x64"
	if runtime.GOOS == "windows" {
		link = "https://drop.lzart.com.br/downloads/Drop-cli-win_x64.exe"
	}
	for _, tt := range []struct {
		name      string
		announced int
		stderr    []string
	}{
		{"scenario Newer release", build.ClientVersion + 1, []string{"Há uma versão nova do Drop. Baixe em " + link}},
		{"scenario Same release, other build", build.ClientVersion, nil},
		{"scenario Older server", build.ClientVersion - 1, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, options{quick: true, host: true})
			welcome := tui.ServerEvent{Connected: true, ClientVersion: tt.announced}
			r.run(t, welcome, tui.ServerEvent{}, welcome, ended(tui.OutcomeEnded))
			r.checkOutput(t, []string{
				"Sem conexão com o servidor. Reconectando…", "Conexão restabelecida.", endedLine,
			}, tt.stderr)
		})
	}
}

func TestQuickForeignText(t *testing.T) {
	const hostile = "a\x1b[2J\r\u202eb\n"
	r := newRig(t, options{quick: true, host: true, files: []string{hostile}, folders: []string{hostile}})
	r.run(t,
		tui.CodeEvent{Code: hostile},
		connected(hostile, "new"),
		ownItem("1", "added1", hostile, 1),
		ownState("1", tui.OwnSending),
		ownFailed("1", hostile),
		tui.AddedProblemEvent{AddedID: "added2", Path: hostile, Reason: "read"},
		offer("1", hostile, 1),
		received("1", tui.ReceivedReceiving),
		done("1", hostile),
		offer("2", hostile, 1),
		tui.OfferRemovedEvent{ID: "2"},
		tui.OfferReceivedEvent{ID: "3", Kind: tui.KindText, Text: hostile},
		ended(tui.OutcomeEnded),
	)
	printed := r.stdout.String() + r.stderr.String()
	if strings.ContainsAny(printed, "\x1b\r\u202e") {
		t.Errorf("printed raw characters: %q", printed)
	}
	if !strings.Contains(printed, "a[2Jb") {
		t.Errorf("names are missing: %q", printed)
	}
}

// The engine does not download a content again by itself once it failed, also
// when the sender offers it under a new ID.
func TestQuickPullsWhatFailedBefore(t *testing.T) {
	fails := func(id string, size int64) []tui.Event {
		return batch(offer(id, "a.jpg", size), received(id, tui.ReceivedPulled), receivedFailed(id, "space"))
	}
	arrives := func(id string) []tui.Event { return batch(received(id, tui.ReceivedPulled), done(id, "a.jpg")) }
	removed := func(id string) tui.Event { return tui.OfferRemovedEvent{ID: id} }
	restarted := connected("Celular", "restarted")
	for _, tt := range []struct {
		name   string
		events []tui.Event
		pulls  []string
		err    string
	}{
		{"sender restarted", slices.Concat(fails("1", 5),
			batch(restarted, offer("2", "a.jpg", 5), removed("1")), arrives("2")), []string{"pull 2"}, ""},
		{"sender restarted, removal still to come", slices.Concat(fails("1", 5),
			batch(restarted, offer("2", "a.jpg", 5)), arrives("2")), []string{"pull 2"}, ""},
		{"offered again on the same link", slices.Concat(fails("1", 5),
			batch(removed("1"), offer("2", "a.jpg", 5)), arrives("2")), []string{"pull 2"}, ""},
		{"new version", slices.Concat(fails("1", 5),
			batch(removed("1"), offer("2", "a.jpg", 7)), arrives("2")), nil, ""},
		{"first version comes back", slices.Concat(fails("1", 5),
			batch(removed("1"), offer("2", "a.jpg", 7), removed("2"), offer("3", "a.jpg", 5)), arrives("3")), []string{"pull 3"}, ""},
		{"first of two failed versions comes back", slices.Concat(fails("1", 5), batch(removed("1")),
			fails("2", 7), batch(removed("2"), offer("3", "a.jpg", 5)), arrives("3")), []string{"pull 3"}, ""},
		{"a name that arrived is no failure", slices.Concat(fails("1", 5),
			batch(offer("2", "a.jpg", 7)), arrives("2"), batch(removed("1"))), nil, ""},
		{"a new version that fails is one", slices.Concat(batch(offer("1", "a.jpg", 5)), arrives("1"),
			fails("2", 7)), nil, text.DownloadsFailed(1)},
		{"two attempts are one failure", slices.Concat(fails("1", 5),
			batch(removed("1")), fails("2", 7)), nil, text.DownloadsFailed(1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t, options{quick: true, code: "4821"})
			err := r.run(t, slices.Concat(batch(connected("Celular", "new")), tt.events, batch(ended(tui.OutcomeEnded)))...)
			if got := errorText(err); got != tt.err {
				t.Errorf("error = %q, want %q", got, tt.err)
			}
			r.checkCalls(t, slices.Concat([]string{"autoDownload true", "join 4821"}, tt.pulls, []string{"end"})...)
		})
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
