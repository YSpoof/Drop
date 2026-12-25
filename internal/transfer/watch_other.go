//go:build !windows

package transfer

// heldByWriter is needed on Windows only: other systems update size and time
// while a file is written.
func heldByWriter(string) bool {
	return false
}
