package desktop

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/windows"
)

var (
	kernel32      = windows.NewLazySystemDLL("kernel32.dll")
	attachConsole = kernel32.NewProc("AttachConsole")
	freeConsole   = kernel32.NewProc("FreeConsole")
)

// attachParentProcess is ATTACH_PARENT_PROCESS, the DWORD -1.
const attachParentProcess = 0xFFFFFFFF

// printLine writes line to a standard stream of the program. A program of the
// Windows GUI subsystem has none unless it is redirected: the line then goes to
// the console that started the program, which is let go at once, because closing
// an attached console ends the program.
func printLine(stream io.Writer, line string) {
	if file, ok := stream.(*os.File); ok && !connected(file) {
		if attached, _, _ := attachConsole.Call(attachParentProcess); attached != 0 {
			defer freeConsole.Call()
			// Read access lets Go see a console and write Unicode to it.
			if console, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
				defer console.Close()
				stream = console
			}
		}
	}
	fmt.Fprintln(stream, line)
}

// connected reports whether file leads to a console, a file or a pipe.
func connected(file *os.File) bool {
	kind, err := windows.GetFileType(windows.Handle(file.Fd()))
	return err == nil && kind != windows.FILE_TYPE_UNKNOWN
}
