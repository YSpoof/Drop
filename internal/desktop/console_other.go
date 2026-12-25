//go:build !windows

package desktop

import (
	"fmt"
	"io"
)

// printLine writes line to a standard stream of the program.
func printLine(stream io.Writer, line string) {
	fmt.Fprintln(stream, line)
}
