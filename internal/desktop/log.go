package desktop

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
)

const (
	logName = "desktop.log"
	// oldLogSuffix names the log of the run before.
	oldLogSuffix = ".1"
)

// logFile is desktop.log in the data directory. It keeps records in memory until
// open, so that nothing is written before it is known whose log the file is.
//
// Never log the secret of the local server or its cookie, a ticket, a session
// code, a received text, or the name or path of a transferred file, including
// the paths of the arguments. Errors of the file system hold paths: log
// text.ErrorDetail of them.
type logFile struct {
	path string
	mu   sync.Mutex
	// out is a *bytes.Buffer until open, then the file, and io.Discard when
	// there is none.
	out io.Writer
}

func newLogFile(dir string) *logFile {
	return &logFile{path: filepath.Join(dir, logName), out: &bytes.Buffer{}}
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.Write(p)
}

// open appends the records so far to the file, which then receives all further
// ones and the crash output of Go. With keepBefore the file of the run before is
// first moved aside, replacing the older one. It does nothing after the first
// call.
func (l *logFile) open(keepBefore bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	held, waiting := l.out.(*bytes.Buffer)
	if !waiting {
		return nil
	}
	l.out = io.Discard
	var moveErr error
	if keepBefore {
		if err := os.Rename(l.path, l.path+oldLogSuffix); !errors.Is(err, fs.ErrNotExist) {
			moveErr = err
		}
	}
	file, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return errors.Join(moveErr, err)
	}
	l.out = file
	_, writeErr := file.Write(held.Bytes())
	return errors.Join(moveErr, writeErr, debug.SetCrashOutput(file, debug.CrashOptions{}))
}

// close writes what is still in memory and closes the file. Later records are
// dropped.
func (l *logFile) close() error {
	err := l.open(false)
	l.mu.Lock()
	defer l.mu.Unlock()
	if file, ok := l.out.(*os.File); ok {
		l.out = io.Discard
		err = errors.Join(err, file.Close())
	}
	return err
}

// isTerminal reports whether stream is a terminal or another character device.
func isTerminal(stream io.Writer) bool {
	file, ok := stream.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&fs.ModeCharDevice != 0
}
