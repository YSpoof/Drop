package window

// takeForeground does nothing, because on Linux only the browser itself can ask
// for the front.
func takeForeground(int) {}
