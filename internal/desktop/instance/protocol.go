package instance

// A second start sends one line and waits for one line:
//
//	{"v":1,"paths":["L2hvbWUvYW5hL2EudHh0"]}
//	{"ok":true}
//
// The paths are in Base64, because a path on Linux can hold bytes that are not
// UTF-8.

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"time"
)

const (
	version = 1
	// maxRequest and maxAnswer are the longest lines, with their line end.
	maxRequest = 4 << 20
	maxAnswer  = 64
	// readTimeout and writeTimeout limit what the app waits for the other side.
	readTimeout  = startWait
	writeTimeout = time.Second
)

type request struct {
	V     int      `json:"v"`
	Paths [][]byte `json:"paths"`
}

type answer struct {
	OK bool `json:"ok"`
}

func encodeRequest(paths []string) ([]byte, error) {
	r := request{V: version, Paths: make([][]byte, len(paths))}
	for n, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		r.Paths[n] = []byte(absolute)
	}
	line, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	if len(line) >= maxRequest {
		return nil, errors.New("too many paths for one request")
	}
	return append(line, '\n'), nil
}

// readRequest reads one request and returns its paths.
func readRequest(from io.Reader) ([]string, error) {
	line, err := bufio.NewReader(io.LimitReader(from, maxRequest)).ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("no whole line: %w", err)
	}
	var r request
	if err := json.Unmarshal(line, &r); err != nil {
		return nil, err
	}
	if r.V != version {
		return nil, fmt.Errorf("version %d", r.V)
	}
	paths := make([]string, len(r.Paths))
	for n, path := range r.Paths {
		paths[n] = string(path)
		if !filepath.IsAbs(paths[n]) {
			return nil, fmt.Errorf("relative path %q", paths[n])
		}
	}
	return paths, nil
}

// serve answers one second start. It gives no answer when the instance closes,
// so that the second start waits for the lock.
func (i *Instance) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
	// Closing ends a read that waits, and leaves writing possible.
	defer context.AfterFunc(i.closing, func() { _ = conn.SetReadDeadline(time.Unix(1, 0)) })()
	paths, err := readRequest(conn)
	if i.closing.Err() != nil || err == nil && !i.deliver(paths) {
		return
	}
	line, _ := json.Marshal(answer{OK: err == nil}) // a bool always encodes
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, _ = conn.Write(append(line, '\n')) // the second start may be gone
}

// send gives the request line to the app at socket and waits for its answer,
// until ctx ends.
func send(ctx context.Context, socket string, line []byte) error {
	conn, err := new(net.Dialer).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	allowForeground()
	if _, err := conn.Write(line); err != nil {
		return err
	}
	reply, err := bufio.NewReader(io.LimitReader(conn, maxAnswer)).ReadBytes('\n')
	if err != nil {
		return err
	}
	var a answer
	if err := json.Unmarshal(reply, &a); err != nil {
		return err
	}
	if !a.OK {
		return ErrRefused
	}
	return nil
}
