package window

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// slack is what a busy computer may add to a time limit.
const slack = 4 * time.Second

// patience is the longest wait for something that has no time limit of its own.
// A busy disk makes the browser slow.
const patience = 30 * time.Second

// peer is the side of the browser, scripted by a test.
type peer struct {
	t   *testing.T
	in  *bufio.Reader
	out *os.File
	// inFile is the end that in reads.
	inFile *os.File
}

func newTestPipe(t *testing.T) (*pipe, *peer) {
	t.Helper()
	peerIn, to, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	from, peerOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p := newPipe(from, to)
	t.Cleanup(func() {
		p.close()
		peerIn.Close()
		peerOut.Close()
	})
	return p, &peer{t: t, in: bufio.NewReader(peerIn), out: peerOut, inFile: peerIn}
}

// received is a command as the browser sees it.
type received struct {
	ID        int64          `json:"id"`
	Method    string         `json:"method"`
	SessionID string         `json:"sessionId"`
	Params    jsontext.Value `json:"params"`
}

// next reads a command. It returns false at the end of the pipe.
func (b *peer) next() (received, bool) {
	var c received
	frame, err := b.in.ReadBytes(0)
	if err != nil {
		return c, false
	}
	if err := json.Unmarshal(frame[:len(frame)-1], &c); err != nil {
		b.t.Errorf("command %q: %v", frame, err)
	}
	return c, true
}

func (b *peer) write(format string, args ...any) {
	if _, err := fmt.Fprintf(b.out, format+"\x00", args...); err != nil {
		b.t.Errorf("write: %v", err)
	}
}

func TestCall(t *testing.T) {
	p, browser := newTestPipe(t)
	go func() {
		c, _ := browser.next()
		if c.Method != "Target.attachToTarget" || c.SessionID != "" || string(c.Params) != `{"targetId":"T"}` {
			t.Errorf("command to the browser: %+v", c)
		}
		browser.write(`{"id":%d,"result":{"sessionId":"S"}}`, c.ID)
		c, _ = browser.next()
		if c.Method != "Page.reload" || c.SessionID != "S" || c.Params != nil {
			t.Errorf("command to the session: %+v", c)
		}
		browser.write(`{"id":%d,"error":{"code":-32000,"message":"Not attached"},"sessionId":"S"}`, c.ID)
	}()
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	err := p.call(t.Context(), "", "Target.attachToTarget", map[string]string{"targetId": "T"}, &attached)
	if err != nil || attached.SessionID != "S" {
		t.Fatalf("got %+v, %v", attached, err)
	}
	err = p.call(t.Context(), "S", "Page.reload", nil, nil)
	refused, ok := errors.AsType[*protocolError](err)
	if !ok || refused.Code != -32000 || !strings.Contains(err.Error(), "Page.reload: Not attached") {
		t.Fatalf("refused call: %v", err)
	}
}

func TestConcurrentCalls(t *testing.T) {
	p, browser := newTestPipe(t)
	const count = 200
	// The browser answers in pairs, the later command first.
	go func() {
		for range count / 2 {
			first, _ := browser.next()
			second, _ := browser.next()
			for _, c := range []received{second, first} {
				browser.write(`{"id":%d,"result":%s}`, c.ID, c.Params)
			}
		}
	}()
	var calls sync.WaitGroup
	for i := range count {
		calls.Go(func() {
			var got int
			if err := p.call(t.Context(), "", "Echo", i, &got); err != nil || got != i {
				t.Errorf("call %d got %d, %v", i, got, err)
			}
		})
	}
	calls.Wait()
}

func TestEvents(t *testing.T) {
	p, browser := newTestPipe(t)
	seen := make(chan string, 10)
	record := func(name string) func(jsontext.Value) {
		return func(params jsontext.Value) { seen <- name + string(params) }
	}
	p.on("", "E", record("browser"))
	offFirst := p.on("S", "E", record("first"))
	p.on("S", "E", record("second"))
	expect := func(want ...string) {
		t.Helper()
		for _, w := range want {
			if got := receive(t, seen); got != w {
				t.Errorf("event %q, want %q", got, w)
			}
		}
	}
	browser.write(`{"method":"E","params":{"n":1},"sessionId":"S"}`)
	browser.write(`{"method":"E","params":{"n":2}}`)
	expect(`first{"n":1}`, `second{"n":1}`, `browser{"n":2}`)

	offFirst()
	offFirst()
	browser.write(`{"method":"E","params":{"n":3},"sessionId":"other"}`)
	browser.write(`{"method":"Unknown","params":{},"sessionId":"S"}`)
	browser.write(`{"method":"E","params":{"n":4},"sessionId":"S"}`)
	expect(`second{"n":4}`)
}

func TestHandlerCanSend(t *testing.T) {
	p, browser := newTestPipe(t)
	p.on("S", "Fetch.requestPaused", func(jsontext.Value) {
		if err := p.send("S", "Fetch.failRequest", map[string]string{"requestId": "R"}); err != nil {
			t.Error(err)
		}
	})
	browser.write(`{"method":"Fetch.requestPaused","params":{},"sessionId":"S"}`)
	if c, ok := browser.next(); !ok || c.Method != "Fetch.failRequest" || c.SessionID != "S" {
		t.Errorf("the browser got %+v", c)
	}
}

// answerOfSize is an answer of exactly size bytes without the zero byte.
func answerOfSize(id int64, size int) string {
	head, tail := fmt.Sprintf(`{"id":%d,"result":"`, id), `"}`
	return head + strings.Repeat("x", size-len(head)-len(tail)) + tail
}

func TestLargeAnswers(t *testing.T) {
	p, browser := newTestPipe(t)
	go func() {
		for _, size := range []int{maxMessage, maxMessage + 1, 3 * maxMessage, 100} {
			c, _ := browser.next()
			// An event above the limit is skipped as well.
			browser.write(`{"method":"E","params":"%s"}`, strings.Repeat("x", maxMessage))
			browser.write("%s", answerOfSize(c.ID, size))
		}
	}()
	p.on("", "E", func(jsontext.Value) { t.Error("an event above the limit was delivered") })
	for i, want := range []error{nil, errTooLarge, errTooLarge, nil} {
		var result string
		if err := p.call(t.Context(), "", "Get", nil, &result); !errors.Is(err, want) || (want == nil) != (result != "") {
			t.Errorf("answer %d: %d bytes, %v; want error %v", i, len(result), err, want)
		}
	}
}

func TestMessagesThatAreNotValid(t *testing.T) {
	p, browser := newTestPipe(t)
	go func() {
		c, _ := browser.next()
		browser.write(`nonsense`)
		browser.write(`{"id":%d,"result":`, c.ID)
		c, _ = browser.next()
		browser.write(`{"id":%d,"result":{"title":"a\ud800b"}}`, c.ID)
	}()
	if err := p.call(t.Context(), "", "Get", nil, nil); err == nil || errors.Is(err, errPipeEnded) {
		t.Errorf("a broken answer gave %v", err)
	}
	var page struct {
		Title string `json:"title"`
	}
	if err := p.call(t.Context(), "", "Get", nil, &page); err != nil || page.Title != "a\ufffdb" {
		t.Errorf("a title with half a surrogate pair gave %q, %v", page.Title, err)
	}
}

func TestCallEndsWithItsContext(t *testing.T) {
	p, browser := newTestPipe(t)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		browser.next()
		cancel()
	}()
	if err := p.call(ctx, "", "Get", nil, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled call: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) != 0 {
		t.Errorf("%d calls left", len(p.calls))
	}
}

func TestBrowserClosesThePipe(t *testing.T) {
	p, browser := newTestPipe(t)
	handled := false
	p.on("", "Target.detachedFromTarget", func(jsontext.Value) {
		time.Sleep(50 * time.Millisecond)
		handled = true
	})
	go func() {
		// The two commands arrive in any order.
		for range 2 {
			if c, _ := browser.next(); c.Method == "Answered" {
				browser.write(`{"id":%d,"result":7}`, c.ID)
			}
		}
		browser.write(`{"method":"Target.detachedFromTarget","params":{}}`)
		browser.out.Close()
		browser.inFile.Close()
	}()
	var answered int
	first := make(chan error, 1)
	go func() { first <- p.call(t.Context(), "", "Answered", nil, &answered) }()
	if err := p.call(t.Context(), "", "Unanswered", nil, nil); !errors.Is(err, errPipeEnded) || !errors.Is(err, io.EOF) {
		t.Errorf("open call: %v", err)
	}
	receive(t, p.ended)
	if !handled {
		t.Error("the pipe ended before the handler of its last event returned")
	}
	if err := receive(t, first); err != nil || answered != 7 {
		t.Errorf("answered call: %d, %v", answered, err)
	}
	if err := p.call(t.Context(), "", "Late", nil, nil); !errors.Is(err, errPipeEnded) {
		t.Errorf("late call: %v", err)
	}
	if err := p.send("", "Late", nil); !errors.Is(err, errPipeEnded) {
		t.Errorf("late command: %v", err)
	}
}

func TestBrowserStopsReading(t *testing.T) {
	t.Parallel()
	p, _ := newTestPipe(t)
	start := time.Now()
	// More than a pipe of the system holds.
	err := p.call(t.Context(), "", "Set", strings.Repeat("x", 1<<20), nil)
	if !errors.Is(err, errPipeEnded) || !strings.Contains(err.Error(), "stopped reading") {
		t.Errorf("call: %v", err)
	}
	if took := time.Since(start); took < writeLimit || took > writeLimit+slack {
		t.Errorf("the pipe ended after %v, want %v", took, writeLimit)
	}
}

func TestClose(t *testing.T) {
	p, browser := newTestPipe(t)
	result := make(chan error, 1)
	go func() { result <- p.call(t.Context(), "", "Get", nil, nil) }()
	browser.next()
	p.close()
	p.close()
	if err := receive(t, result); !errors.Is(err, errPipeEnded) {
		t.Errorf("open call: %v", err)
	}
	if _, ok := browser.next(); ok {
		t.Error("the browser does not see the end of the pipe")
	}
}

// receive waits for a value or the close of a channel, at most for patience.
func receive[T any](t *testing.T, from <-chan T) T {
	t.Helper()
	select {
	case value := <-from:
		return value
	case <-time.After(patience):
		t.Fatalf("nothing arrived within %v", patience)
		panic("unreachable")
	}
}
