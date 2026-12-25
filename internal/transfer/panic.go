package transfer

// guard is deferred first in each goroutine of this package. It hands a panic to
// onPanic, and the goroutine ends. Without onPanic the panic goes on and ends
// the process.
func guard(onPanic func(value any)) {
	if onPanic == nil {
		return
	}
	if value := recover(); value != nil {
		onPanic(value)
	}
}

// launch runs f on a goroutine that Close waits for.
func (e *Engine) launch(f func()) {
	e.goroutines.Go(func() {
		defer guard(e.onPanic)
		f()
	})
}

// reportPanic ends the engine and hands its first panic to the client. The end
// of the loop ends all that waits for it: Serve, the queues and the workers.
func (e *Engine) reportPanic(value any, report func(value any)) {
	e.panicOnce.Do(func() {
		close(e.panicked)
		e.cancel()
		<-e.done // No event follows the report.
		report(value)
	})
}
