package window

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	// maxMessage is the size of the largest message that is accepted from the
	// browser. A larger one is skipped.
	maxMessage = 4 << 20
	// callLimit is the longest time that a call waits for its answer.
	callLimit = 10 * time.Second
	// writeLimit is the longest time that the browser may leave a command
	// unread. After that the pipe ends.
	writeLimit = 5 * time.Second
)

var (
	// errPipeEnded is the error of every call after the end of the pipe.
	errPipeEnded = errors.New("the pipe to the browser ended")
	errTooLarge  = errors.New("the answer has more than 4 MiB")
)

// lenient accepts what the browser may pass on from a page, such as half a
// surrogate pair in a title.
var lenient = json.JoinOptions(jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true))

// command is a message to the browser.
type command struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	SessionID string `json:"sessionId,omitzero"`
	Params    any    `json:"params,omitzero"`
}

// message is a message from the browser: an answer when it has an ID, else an
// event.
type message struct {
	ID        int64          `json:"id"`
	Method    string         `json:"method"`
	SessionID string         `json:"sessionId"`
	Params    jsontext.Value `json:"params"`
	Result    jsontext.Value `json:"result"`
	Error     *protocolError `json:"error"`
}

// protocolError is the answer of the browser to a command that it refuses.
type protocolError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *protocolError) Error() string { return fmt.Sprintf("%s (%d)", e.Message, e.Code) }

// answer is the outcome of a call.
type answer struct {
	result jsontext.Value
	err    error
}

type eventKey struct{ session, method string }

type subscriber struct{ handle func(params jsontext.Value) }

// pipe is a client for the DevTools protocol over --remote-debugging-pipe. Each
// message is JSON that ends with a zero byte.
//
// Two goroutines own the two directions. Only readMessages reads, and it runs
// the event handlers, one at a time and in order. Only writeCommands writes; it
// takes its frames from commands, which every goroutine may fill. The pipe ends
// when the browser closes it, when the browser stops reading, or by close.
type pipe struct {
	from     *os.File
	to       *os.File
	commands chan []byte
	// ended is closed at the end of the pipe. When the browser ended it, the
	// handlers of all earlier events have returned by then.
	ended   chan struct{}
	endOnce sync.Once
	cause   error // why the pipe ended, valid once ended is closed

	mu          sync.Mutex // guards the fields below
	lastID      int64
	calls       map[int64]chan answer
	subscribers map[eventKey][]*subscriber
}

// newPipe starts a client on the two ends that Drop keeps, and owns them.
func newPipe(from, to *os.File) *pipe {
	p := &pipe{
		from:        from,
		to:          to,
		commands:    make(chan []byte, 64),
		ended:       make(chan struct{}),
		calls:       map[int64]chan answer{},
		subscribers: map[eventKey][]*subscriber{},
	}
	go p.readMessages()
	go p.writeCommands()
	return p
}

// close ends the pipe from the side of Drop.
func (p *pipe) close() { p.end(errors.New("closed by Drop")) }

func (p *pipe) end(cause error) {
	p.endOnce.Do(func() {
		p.cause = fmt.Errorf("%w: %w", errPipeEnded, cause)
		close(p.ended)
		// On Windows a blocked read or write returns only when the browser is
		// gone. Nothing waits for these goroutines.
		p.from.Close()
		p.to.Close()
	})
}

// call sends a command to a session, or to the browser itself when session is
// empty, and waits at most callLimit for the answer. It decodes the result into
// result unless that is nil. An event handler must use send instead, because no
// answer is read while it runs.
func (p *pipe) call(ctx context.Context, session, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	answers := make(chan answer, 1)
	id := p.newID(answers)
	defer p.forget(id)
	if err := p.enqueue(ctx, command{id, method, session, params}); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	got, err := p.wait(ctx, answers)
	if err == nil {
		err = got.err
	}
	if err == nil && result != nil {
		err = json.Unmarshal(got.result, result, lenient)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}

// wait returns the answer to a call. One that arrived before the pipe ended
// still counts.
func (p *pipe) wait(ctx context.Context, answers <-chan answer) (answer, error) {
	select {
	case got := <-answers:
		return got, nil
	case <-ctx.Done():
		return answer{}, context.Cause(ctx)
	case <-p.ended:
	}
	select {
	case got := <-answers:
		return got, nil
	default:
		return answer{}, p.cause
	}
}

// send sends a command without waiting for its answer. It fails only when the
// command cannot be encoded or the pipe ended.
func (p *pipe) send(session, method string, params any) error {
	err := p.enqueue(context.Background(), command{p.newID(nil), method, session, params})
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}

// on calls handle for each event with this method in a session, or in the
// browser itself when session is empty. The handlers of one event run in the
// order of their subscription. They run on the goroutine that reads, so they
// must return soon and must not use call. The returned function ends the
// subscription; a handler that is already running is not waited for.
func (p *pipe) on(session, method string, handle func(params jsontext.Value)) (off func()) {
	key := eventKey{session, method}
	added := &subscriber{handle}
	p.mu.Lock()
	defer p.mu.Unlock()
	// The lists are replaced and never changed, because dispatch reads them
	// without the lock.
	p.subscribers[key] = append(slices.Clip(p.subscribers[key]), added)
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		rest := slices.DeleteFunc(slices.Clone(p.subscribers[key]), func(s *subscriber) bool { return s == added })
		if len(rest) == 0 {
			delete(p.subscribers, key)
			return
		}
		p.subscribers[key] = rest
	}
}

// newID returns the number of a new command. Its answer goes to answers, or
// nowhere when that is nil.
func (p *pipe) newID(answers chan answer) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastID++
	if answers != nil {
		p.calls[p.lastID] = answers
	}
	return p.lastID
}

func (p *pipe) forget(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.calls, id)
}

func (p *pipe) enqueue(ctx context.Context, c command) error {
	frame, err := json.Marshal(c)
	if err != nil {
		return err
	}
	select {
	case <-p.ended:
		return p.cause
	default:
	}
	select {
	case p.commands <- append(frame, 0):
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-p.ended:
		return p.cause
	}
}

func (p *pipe) writeCommands() {
	for {
		select {
		case <-p.ended:
			return
		case frame := <-p.commands:
			stalled := time.AfterFunc(writeLimit, func() { p.end(errors.New("the browser stopped reading")) })
			if _, err := p.to.Write(frame); err != nil {
				// The browser is ending. Its last events may still be unread,
				// so the end is left to the reader, or else to the timer.
				return
			}
			stalled.Stop()
		}
	}
}

func (p *pipe) readMessages() {
	in := bufio.NewReaderSize(p.from, maxMessage+1)
	for {
		frame, err := in.ReadSlice(0)
		if errors.Is(err, bufio.ErrBufferFull) {
			id := answerID(frame)
			err = skipMessage(in)
			p.deliver(id, answer{err: errTooLarge})
			if err == nil {
				continue
			}
		}
		if err != nil {
			p.end(err)
			return
		}
		p.dispatch(frame[:len(frame)-1])
	}
}

// skipMessage reads up to the end of the current message.
func skipMessage(in *bufio.Reader) error {
	for {
		_, err := in.ReadSlice(0)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}

// answerID reads the number of an answer from its first bytes, where the
// browser puts it. It returns 0 for an event.
func answerID(start []byte) int64 {
	digits, found := bytes.CutPrefix(start, []byte(`{"id":`))
	if !found {
		return 0
	}
	end := bytes.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' })
	id, _ := strconv.ParseInt(string(digits[:max(end, 0)]), 10, 64)
	return id
}

func (p *pipe) dispatch(frame []byte) {
	var m message
	if err := json.Unmarshal(frame, &m, lenient); err != nil {
		p.deliver(answerID(frame), answer{err: err})
		return
	}
	if m.ID != 0 {
		got := answer{result: m.Result}
		if m.Error != nil {
			got.err = m.Error
		}
		p.deliver(m.ID, got)
		return
	}
	p.mu.Lock()
	subscribers := p.subscribers[eventKey{m.SessionID, m.Method}]
	p.mu.Unlock()
	for _, s := range subscribers {
		s.handle(m.Params)
	}
}

// deliver hands an answer to its call, if one still waits for it.
func (p *pipe) deliver(id int64, got answer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if answers, waiting := p.calls[id]; waiting {
		delete(p.calls, id)
		answers <- got
	}
}
