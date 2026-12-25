package rtc

import (
	"context"
	"time"
)

// clock is the source of time of a session.
type clock struct {
	// now returns the wall clock time, which goes on while the computer sleeps.
	now func() time.Time
	// running returns the time since a fixed moment. It goes on while the process
	// is stopped, and on most systems stands still while the computer sleeps.
	running func() time.Duration
	// afterFunc runs f on another goroutine after d, unless stop is called
	// before.
	afterFunc func(d time.Duration, f func()) (stop func())
	// withTimeout is context.WithTimeout.
	withTimeout func(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

var processStart = time.Now()

var systemClock = clock{
	// Round removes the monotonic reading, which stands still during sleep.
	now:     func() time.Time { return time.Now().Round(0) },
	running: func() time.Duration { return time.Since(processStart) },
	afterFunc: func(d time.Duration, f func()) func() {
		t := time.AfterFunc(d, f)
		return func() { t.Stop() }
	},
	withTimeout: context.WithTimeout,
}

// suspendLimit is how long this client may not run before its link counts as
// lost. The peer gives a link up after at most 10 seconds without packets.
const suspendLimit = 12 * time.Second

// moment is one reading of both times of a clock.
type moment struct {
	wall    time.Time
	running time.Duration
}

func (c clock) moment() moment { return moment{c.now(), c.running()} }

// suspended reports whether the client may not have run for longer than
// suspendLimit between two moments that are normally countInterval apart. After
// the sleep of the computer, the wall clock is ahead of the running time by the
// length of the sleep. After a stop of the process, both are late.
func suspended(from, to moment) bool {
	running := to.running - from.running
	asleep := to.wall.Sub(from.wall) - running
	return max(asleep, running) > suspendLimit
}

// timer makes the loop of a session run a function later. Only the loop uses it.
type timer struct {
	s      *Session
	cancel func() // nil while the timer is not running
	run    int    // tells a call of an earlier start from the current one
}

// start replaces what the timer has to do.
func (t *timer) start(d time.Duration, f func()) {
	t.stop()
	run := t.run
	t.cancel = t.s.clock.afterFunc(d, func() {
		defer guard(t.s.onPanic)
		t.s.post(func() {
			if t.run == run {
				t.stop()
				f()
			}
		})
	})
}

func (t *timer) stop() {
	t.run++
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
}

func (t *timer) running() bool { return t.cancel != nil }
