// Package instance keeps one desktop app running for each user. The app holds
// the lock of a file in its data directory and listens on a socket beside it. A
// second start hands its paths to that app over the socket.
//
// Only the same user can use the socket: on Linux it has mode 0600 in a
// directory with mode 0700, on Windows the access list of %LocalAppData%, where
// the data directory is, protects it.
//
// A file system without locks gives the lock to every start. A socket that
// accepts then tells that an app runs.
package instance

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"drop/internal/filelock"
)

const (
	lockName   = "desktop.lock"
	socketName = "desktop.sock"
	// maxSocketPath is the longest path of a socket, in bytes: its address
	// holds 108 with the ending NUL.
	maxSocketPath = 107
	// startWait is how long a second start waits for the running app to end or
	// to answer.
	startWait  = 10 * time.Second
	retryEvery = 100 * time.Millisecond
	// maxConnections is how many second starts the app serves at once. Each may
	// make it hold a line of maxRequest bytes.
	maxConnections = 64
)

// tryLock is replaced by the tests, to act as a file system without locks.
var tryLock = filelock.TryLock

var (
	// ErrHandedOver means that another app runs and has taken the paths.
	ErrHandedOver = errors.New("instance: the running app took the paths")
	// ErrNoAnswer means that the running app neither ended nor answered in time.
	ErrNoAnswer = errors.New("instance: the running app does not answer")
	// ErrRefused means that the running app refused the request.
	ErrRefused = errors.New("instance: the running app refused the request")
)

// Request is what a second start asks of the running app: to add the paths, if
// there are any, and to raise its window.
type Request struct {
	// Paths are absolute.
	Paths []string
	// Done tells the second start that the paths are in the list.
	Done func()
}

// Instance is the one running app: it holds the lock and listens on the socket.
type Instance struct {
	requests  chan Request
	closing   context.Context
	wg        sync.WaitGroup
	socketErr error
	close     func()
	release   func()
}

// Start makes this process the one running app, with its data in dir, which
// exists and only its owner can use. When another app runs, Start hands paths to
// it, made absolute, and returns ErrHandedOver. While that app is closing or not
// yet listening, Start tries for up to 10 seconds, and it becomes the app when
// the other one ends in this time.
// The paths of a process that becomes the app stay with the caller.
func Start(ctx context.Context, dir string, paths []string) (*Instance, error) {
	socket := filepath.Join(dir, socketName)
	ctx, cancel := context.WithTimeoutCause(ctx, startWait, ErrNoAnswer)
	defer cancel()
	retry := time.NewTicker(retryEvery)
	defer retry.Stop()
	var line []byte
	for {
		file, err := lock(dir)
		if err == nil {
			if !accepts(ctx, socket) {
				return open(file, socket), nil
			}
			// Another app has the socket, so this lock does not tell anything.
			unlock(file)
			err = filelock.ErrLocked
		}
		if !errors.Is(err, filelock.ErrLocked) {
			return nil, fmt.Errorf("instance: lock: %w", err)
		}
		if line == nil {
			if line, err = encodeRequest(paths); err != nil {
				return nil, fmt.Errorf("instance: %w", err)
			}
		}
		// A request is sent again only after its connection ended without an
		// answer, which means that the app did not keep it.
		switch err = send(ctx, socket, line); {
		case err == nil:
			return nil, ErrHandedOver
		case errors.Is(err, ErrRefused):
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("instance: %w (last attempt: %v)", context.Cause(ctx), err)
		case <-retry.C:
		}
	}
}

// lock opens the lock file of dir and locks it.
func lock(dir string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := tryLock(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func unlock(file *os.File) {
	filelock.Unlock(file)
	_ = file.Close()
}

// accepts reports whether an app listens on socket.
func accepts(ctx context.Context, socket string) bool {
	conn, err := new(net.Dialer).DialContext(ctx, "unix", socket)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// open is the app that holds the lock of file.
func open(file *os.File, socket string) *Instance {
	closing, cancel := context.WithCancel(context.Background())
	i := &Instance{requests: make(chan Request), closing: closing}
	var listener *net.UnixListener
	listener, i.socketErr = listen(socket)
	if listener != nil {
		i.wg.Go(func() { i.accept(listener) })
	}
	i.close = sync.OnceFunc(func() {
		cancel()
		if listener != nil {
			_ = listener.Close() // also removes the socket
		}
		i.wg.Wait()
		close(i.requests)
	})
	i.release = sync.OnceFunc(func() {
		i.Close()
		unlock(file)
	})
	return i
}

// listen serves the socket. Only the holder of the lock may call it, after it
// found that nothing accepts there, so a file that is already there is left from
// an app that died.
func listen(socket string) (*net.UnixListener, error) {
	if len(socket) > maxSocketPath {
		return nil, fmt.Errorf("instance: the socket path %s has %d bytes, the limit is %d", socket, len(socket), maxSocketPath)
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("instance: stale socket: %w", err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("instance: %w", err)
	}
	// On Windows the mode does not restrict access.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(socket, 0o600); err != nil {
			_ = listener.Close()
			return nil, fmt.Errorf("instance: %w", err)
		}
	}
	return listener, nil
}

// Requests delivers what second starts ask for. A second start waits until the
// app has received its request and called Done. Close closes the channel.
func (i *Instance) Requests() <-chan Request { return i.requests }

// SocketError says why the app has no socket, or is nil. Without a socket a
// second start cannot reach the app and ends with ErrNoAnswer.
func (i *Instance) SocketError() error { return i.socketErr }

// Close closes the socket and keeps the lock, so that a new start waits for the
// app to end. A request without Done gets no answer. Close does not wait for the
// app and may be called more than once.
func (i *Instance) Close() { i.close() }

// Release closes the socket, if Close did not, and then releases the lock. It is
// the last step of the app and may be called more than once.
func (i *Instance) Release() { i.release() }

func (i *Instance) accept(listener *net.UnixListener) {
	// Further connections wait in the queue of the socket until one ends, so
	// nothing of them is held.
	slots := make(chan struct{}, maxConnections)
	for {
		select {
		case slots <- struct{}{}:
		case <-i.closing.Done():
			return
		}
		conn, err := listener.Accept()
		switch {
		case errors.Is(err, net.ErrClosed):
			return
		case err != nil: // passes, such as no free file descriptor
			<-slots
			time.Sleep(retryEvery)
		default:
			i.wg.Go(func() {
				defer func() { <-slots }()
				i.serve(conn)
			})
		}
	}
}

// deliver gives paths to the app and waits for Done. It reports false when the
// instance closes first.
func (i *Instance) deliver(paths []string) bool {
	done := make(chan struct{})
	select {
	case i.requests <- Request{Paths: paths, Done: sync.OnceFunc(func() { close(done) })}:
	case <-i.closing.Done():
		return false
	}
	select {
	case <-done:
		return true
	case <-i.closing.Done():
	}
	// Both may be ready: a request that is done is answered.
	select {
	case <-done:
		return true
	default:
		return false
	}
}
