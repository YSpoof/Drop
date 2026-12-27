package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/transfer"
	"drop/internal/tui"
)

// scriptLink is a link in memory to a peer whose messages the test writes. It
// is the end of the engine.
type scriptLink struct {
	t       *testing.T
	control chan []byte // to the engine
	frames  chan []byte // to the engine; nothing is sent
	// told has the messages of the engine, and ended a value for each stream
	// that it sent completely.
	told  chan transfer.Message
	ended chan struct{}
	done  chan struct{}
}

func newScriptLink(t *testing.T) *scriptLink {
	return &scriptLink{
		t:       t,
		control: make(chan []byte, 100),
		frames:  make(chan []byte),
		told:    make(chan transfer.Message, 100),
		ended:   make(chan struct{}, 100),
		done:    make(chan struct{}),
	}
}

func (l *scriptLink) SendControl(data []byte) error {
	m, err := transfer.Decode(data)
	if err != nil {
		l.t.Errorf("message %s: %v", data, err)
		return nil
	}
	l.told <- m
	return nil
}

func (l *scriptLink) SendFrame(_ context.Context, frame []byte) error {
	if len(frame) == transfer.FrameHeaderSize {
		l.ended <- struct{}{}
	}
	return nil
}

func (l *scriptLink) ControlBuffered() int   { return 0 }
func (l *scriptLink) FrameSize() int         { return transfer.DefaultFrameSize }
func (l *scriptLink) Control() <-chan []byte { return l.control }
func (l *scriptLink) Frames() <-chan []byte  { return l.frames }
func (l *scriptLink) Done() <-chan struct{}  { return l.done }
func (l *scriptLink) Close() error           { return nil }

// tell sends messages to the engine.
func (l *scriptLink) tell(messages ...transfer.Message) {
	for _, m := range messages {
		data, err := transfer.Encode(m)
		if err != nil {
			l.t.Error(err)
			return
		}
		l.control <- data
	}
}

// pull pulls a file and waits for the end of its content.
func (l *scriptLink) pull(ctx context.Context, id string, stream uint32) {
	l.tell(transfer.Pull{Items: []transfer.PullItem{{ID: id, Stream: stream}}})
	select {
	case <-l.ended:
	case <-ctx.Done():
	}
}

// offers returns the identifiers of the first offers of the engine.
func (l *scriptLink) offers(ctx context.Context) map[string]string {
	ids := map[string]string{}
	for {
		select {
		case m := <-l.told:
			switch m := m.(type) {
			case transfer.FileOffer:
				ids[m.Name] = m.ID
			case transfer.OffersEnd:
				return ids
			}
		case <-ctx.Done():
			return ids
		}
	}
}

// linkedSession is a session that has a scripted link instead of one of rtc.
type linkedSession struct {
	*session
	link *scriptLink
}

func (s linkedSession) Host() {
	go s.Serve(context.Background(), s.link, func(peer transfer.Hello) {
		s.Emit(rtc.LinkState{State: rtc.LinkConnected, DeviceID: peer.DeviceID, PeerName: "Celular", Peer: transfer.PeerNew})
	})
}

// A browser can pull a file again that it has. The program ends when all files
// are delivered, also when such a pull ends early, and counts each file once.
func TestQuickSecondPull(t *testing.T) {
	for name, end := range map[string]func(id string) transfer.Message{
		"stopped": func(id string) transfer.Message { return transfer.Stop{ID: id} },
		"failed": func(id string) transfer.Message {
			return transfer.Fail{ID: id, Reason: transfer.ReasonSpace, Stream: 2}
		},
		"acknowledged": func(id string) transfer.Message { return transfer.Ack{ID: id} },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
			writeFile(t, a, []byte("12345"))
			writeFile(t, b, []byte("1234567"))
			r := newRig(t, options{quick: true, host: true, files: []string{a, b}})
			link := newScriptLink(t)
			r.deps.newSession = func(dir string, emit func(tui.Event)) tui.Session {
				return linkedSession{newSessions(r.launch, "")(dir, emit).(*session), link}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			go func() {
				link.tell(transfer.Hello{
					V: transfer.ProtocolVersion, DeviceID: "phone", SessionID: strings.Repeat("a", transfer.IDLength),
				}, transfer.OffersEnd{})
				ids := link.offers(ctx)
				link.pull(ctx, ids["a.txt"], 1)
				link.tell(transfer.Ack{ID: ids["a.txt"]})
				link.pull(ctx, ids["a.txt"], 2)
				link.tell(end(ids["a.txt"]))
				link.pull(ctx, ids["b.txt"], 3)
				link.tell(transfer.Ack{ID: ids["b.txt"]})
			}()
			if err := runQuick(ctx, r.launch, r.deps); err != nil {
				t.Errorf("error = %v", err)
			}
			if ctx.Err() != nil {
				t.Errorf("quick mode did not end; stdout %q, stderr %q", r.stdout, r.stderr)
			}
			want := config.TransferStats{UploadFiles: 2, UploadBytes: 12}
			if got := r.launch.store.Config().TransferStats; got != want {
				t.Errorf("totals = %+v, want %+v", got, want)
			}
		})
	}
}
