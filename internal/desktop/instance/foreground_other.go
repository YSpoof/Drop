//go:build !windows

package instance

// allowForeground does nothing: only Windows asks for a permission to take the
// foreground.
func allowForeground() {}
