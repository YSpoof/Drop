//go:build linux

// TestSpeed is the measurement of task 7.4 of the native transfer engine. Run it
// from the root of the repository on an otherwise idle computer, and then again
// beside a load generator with DROP_BENCH_LABEL=load:
//
//	DROP_BENCH=1 DROP_BENCH_LABEL=idle CGO_ENABLED=0 scripts/run.sh -m 2G -s 3600 go test -count=1 -v -timeout 55m -run '^TestSpeed$' ./internal/rtc/
//
// Each run logs a line that begins with "speed ", and a table of medians follows.
// DROP_BENCH_SIZE (MiB of each file, 1024) and DROP_BENCH_RUNS (3) shorten it.
// Without the race detector, which would measure itself.
//
// The numbers hold only for the caps of scripts/run.sh: CPUQuota=200% for the
// whole test, which both engines and the signaling server share (Go then sets
// GOMAXPROCS to 2), and CPUWeight=20, nice 19 and idle disk priority, which let
// other programs go first on a busy computer.
package rtc_test

import (
	"cmp"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"text/tabwriter"
	"time"

	"github.com/pion/transport/v5"

	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

const speedFile = "speed.bin"

// speedVariant is one combination of what the measurement varies.
type speedVariant struct {
	receive uint32 // bytes of the receive buffer of pion
	socket  int    // bytes asked for each UDP socket buffer, or 0 for the system default
	both    bool   // a file in each direction at once
}

func (v speedVariant) String() string {
	socket, direction := "default", "one"
	if v.socket > 0 {
		socket = fmt.Sprintf("%dMiB", v.socket>>20)
	}
	if v.both {
		direction = "both"
	}
	return fmt.Sprintf("rcv=%dMiB,sock=%s,dir=%s", v.receive>>20, socket, direction)
}

// speedResult is what one run has measured.
type speedResult struct {
	seconds, mibps, cpu float64
}

func TestSpeed(t *testing.T) {
	if os.Getenv("DROP_BENCH") != "1" {
		t.Skip("a measurement: set DROP_BENCH=1")
	}
	size := speedNumber(t, "DROP_BENCH_SIZE", 1024)
	runs := speedNumber(t, "DROP_BENCH_RUNS", 3)
	label := cmp.Or(os.Getenv("DROP_BENCH_LABEL"), "none")
	if dir := os.Getenv("GOTMPDIR"); dir != "" {
		t.Setenv("TMPDIR", dir) // The files are too large for a /tmp in memory.
	}
	source := filepath.Join(t.TempDir(), speedFile)
	content := writeFile(t, source, int64(size)<<20, 1)

	var variants []speedVariant
	for _, receive := range []uint32{1 << 20, 8 << 20} {
		for _, socket := range []int{0, 4 << 20} {
			for _, both := range []bool{false, true} {
				variants = append(variants, speedVariant{receive: receive, socket: socket, both: both})
			}
		}
	}

	results := map[speedVariant][]speedResult{}
	granted := map[speedVariant]string{}
	// Every variant once in each round, so that a change of the computer's
	// speed during the measurement meets all of them.
	for run := 1; run <= runs; run++ {
		for _, v := range variants {
			t.Run(fmt.Sprintf("%v,run=%d", v, run), func(t *testing.T) {
				sockets := &speedSockets{t: t, ask: v.socket}
				t.Cleanup(rtc.SetSpeedKnobs(v.receive, sockets.tune)) // after the peers are closed
				r, mib := measureSpeed(t, source, content, v.both)
				results[v] = append(results[v], r)
				granted[v] = sockets.String()
				t.Logf("speed label=%s %s run=%d mib=%d s=%.3f mib_per_s=%.1f cpu_s=%.2f %s",
					label, strings.ReplaceAll(v.String(), ",", " "), run, mib, r.seconds, r.mibps, r.cpu, granted[v])
			})
		}
	}

	var table strings.Builder
	w := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "variant\truns\ts\tMiB/s\tCPU s\tUDP")
	for _, v := range variants {
		of := func(value func(speedResult) float64) float64 {
			values := make([]float64, len(results[v]))
			for i, r := range results[v] {
				values[i] = value(r)
			}
			return median(values)
		}
		fmt.Fprintf(w, "%v\t%d\t%.3f\t%.1f\t%.2f\t%s\n", v, len(results[v]),
			of(func(r speedResult) float64 { return r.seconds }),
			of(func(r speedResult) float64 { return r.mibps }),
			of(func(r speedResult) float64 { return r.cpu }),
			granted[v])
	}
	w.Flush()
	t.Logf("medians, label=%s, %d MiB in each direction, GOMAXPROCS=%d of %d CPUs (dir=both: MiB/s of both together)\n%s",
		label, size, runtime.GOMAXPROCS(0), runtime.NumCPU(), table.String())
}

// measureSpeed pairs two engines over a direct link and times the file of the
// host, and with both also that of the guest, from the offer to the delivery. It
// returns the MiB that were moved.
func measureSpeed(t *testing.T, source string, content file, both bool) (speedResult, int64) {
	s := &scene{t: t, url: startDirectSignaling(t), changed: make(chan struct{}, 1)}
	s.host = s.newPeer("host", true)
	s.guest = s.newPeer("guest", true)
	s.host.session = rtc.StartHost(s.host.config())
	s.wait(t, "code of the host", stepLimit, func() bool { return s.host.code != "" })
	s.guest.session = rtc.StartGuest(s.guest.config(), s.host.code)
	s.wait(t, "link", stepLimit, func() bool {
		return s.host.connected(0, transfer.PeerNew) && s.guest.connected(0, transfer.PeerNew)
	})

	senders := []*peer{s.host}
	if both {
		senders = append(senders, s.guest)
	}
	want := map[*peer]map[string]file{}
	for _, p := range senders {
		want[p.other()] = map[string]file{speedFile: content}
	}
	mib := int64(len(senders)) * (content.size >> 20)
	cpu, start := cpuTime(t), time.Now()
	for _, p := range senders {
		p.engine.AddFile(source)
	}
	s.waitArrived(t, "the file", stepLimit+time.Duration(mib)*time.Second, want)
	took := time.Since(start).Seconds()
	used := (cpuTime(t) - cpu).Seconds()

	s.checkItems(t)
	for _, p := range []*peer{s.host, s.guest} {
		checkFiles(t, p, want[p])
	}
	if t.Failed() {
		t.FailNow() // A wrong transfer has no speed.
	}
	return speedResult{seconds: took, mibps: float64(mib) / took, cpu: used}, mib
}

// startDirectSignaling runs a signaling server without the proxy of the other
// end-to-end tests, so that the links have no relay and no throttle. It gives no
// ICE server.
func startDirectSignaling(t *testing.T) (url string) {
	t.Helper()
	hub := signaling.NewHub(signaling.HubConfig{
		Version: "test", ClientVersion: 1,
		ICEServers: []signaling.ICEServer{{URLs: []string{}}}, // An empty list means the default server.
	})
	server := signaling.NewServer(hub, signaling.ServerOptions{})
	var running sync.WaitGroup
	ctx := t.Context()
	running.Go(func() { server.Run(ctx) })
	origin := httptest.NewServer(server)
	t.Cleanup(func() { // ctx has ended by now.
		origin.Close()
		running.Wait()
		http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	})
	return "ws" + strings.TrimPrefix(origin.URL, "http")
}

// speedSockets sets the buffers of the UDP sockets of one run and reads back what
// the kernel has granted. Linux reports twice the size that it has set aside, and
// net.core.rmem_max and wmem_max limit what can be asked for.
type speedSockets struct {
	t   *testing.T
	ask int

	mu                   sync.Mutex
	count, receive, send int // the smallest buffers of count sockets
}

func (s *speedSockets) tune(conn transport.UDPConn) {
	if s.ask > 0 {
		if err := cmp.Or(conn.SetReadBuffer(s.ask), conn.SetWriteBuffer(s.ask)); err != nil {
			s.t.Error(err)
		}
	}
	raw, err := conn.(*net.UDPConn).SyscallConn()
	if err != nil {
		s.t.Error(err)
		return
	}
	var receive, send int
	var receiveErr, sendErr error
	err = raw.Control(func(fd uintptr) {
		receive, receiveErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF)
		send, sendErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF)
	})
	if err := cmp.Or(err, receiveErr, sendErr); err != nil {
		s.t.Error(err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.count == 0 {
		s.receive, s.send = receive, send
	}
	s.count++
	s.receive, s.send = min(s.receive, receive), min(s.send, send)
}

func (s *speedSockets) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("sockets=%d rcvbuf=%dKiB sndbuf=%dKiB", s.count, s.receive>>10, s.send>>10)
}

// cpuTime returns the CPU time that this process has used, user and system.
func cpuTime(t *testing.T) time.Duration {
	t.Helper()
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

// median returns the median of the values, or 0 without any.
func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	return (values[(len(values)-1)/2] + values[len(values)/2]) / 2
}

func speedNumber(t *testing.T, name string, fallback int) int {
	t.Helper()
	n, err := strconv.Atoi(cmp.Or(os.Getenv(name), strconv.Itoa(fallback)))
	if err != nil || n < 1 {
		t.Fatalf("%s is not a positive number: %q", name, os.Getenv(name))
	}
	return n
}
