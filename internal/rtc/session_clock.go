package rtc

import (
	"context"
	"time"
)

// clock is the source of time of a session.
type clock struct {
	// now returns the wall clock time, which goes on while the computer sleeps.
	now func() time.Time
	// afterFunc runs f on another goroutine after d, unless stop is called
	// before.
	afterFunc func(d time.Duration, f func()) (stop func())
	// withTimeout is context.WithTimeout.
	withTimeout func(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

var systemClock = clock{
	// Round removes the monotonic reading, which stands still during sleep.
	now: func() time.Time { return time.Now().Round(0) },
	afterFunc: func(d time.Duration, f func()) func() {
		t := time.AfterFunc(d, f)
		return func() { t.Stop() }
	},
	withTimeout: context.WithTimeout,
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
