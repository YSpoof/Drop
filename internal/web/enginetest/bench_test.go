// The measurements of the browser engine. They are skipped unless
// DROP_WEB_BENCH=1, and make bench-web runs them as
//
//	DROP_WEB_BENCH=1 DROP_WEB_TESTS=1 CGO_ENABLED=0 scripts/run.sh -m 2G -t 512 -s 3600 go test -count=1 -v -timeout 55m -run '^TestBench' ./internal/web/enginetest/
//
// without the race detector, which would be measured with them. DROP_BENCH_SIZE
// (MiB, 1024), DROP_BENCH_FILES (1000) and DROP_BENCH_RUNS (3, of each transfer)
// make a shorter run. The results are the lines that start with "bench:".
package enginetest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"drop/internal/transfer"
	"drop/internal/web/enginetest"
)

const (
	defaultBenchSize  = 1024 // MiB
	defaultBenchFiles = 1000
	defaultBenchRuns  = 3
	// smallFilesLimit is what 1,000 files of 1 KiB may take.
	smallFilesLimit = 30 * time.Second
	// storeTimeout limits one measurement of the store.
	storeTimeout = 10 * time.Minute
)

// benchSetting returns the positive number of the environment variable name, or
// fallback without one. It skips the test when no measurement is asked for.
func benchSetting(t *testing.T, name string, fallback int) int {
	t.Helper()
	if os.Getenv("DROP_WEB_BENCH") != "1" {
		t.Skip("measurements run with make bench-web (DROP_WEB_BENCH=1)")
	}
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 1 {
		t.Fatalf("%s is %q, want a positive number", name, value)
	}
	return number
}

// benchStore runs one function of testdata/benchStore.js in a new browser and
// returns the time that it measured.
func benchStore(t *testing.T, server *enginetest.Server, call string) time.Duration {
	t.Helper()
	p := enginetest.NewProfile(t).Start(t).Open(t, server.URL+blank)
	p.Timeout = storeTimeout
	seconds := enginetest.Eval[float64](t, p, `(async () => (await import("../test/benchStore.js")).`+call+`)()`)
	return time.Duration(seconds * float64(time.Second))
}

// The store alone, through its worker on the private file system (design.md D4).
func TestBenchStore(t *testing.T) {
	files := benchSetting(t, "DROP_BENCH_FILES", defaultBenchFiles)
	size := benchSetting(t, "DROP_BENCH_SIZE", defaultBenchSize)
	server := enginetest.NewServer(t)
	t.Run("small files", func(t *testing.T) {
		took := benchStore(t, server, fmt.Sprintf("smallFiles(%d)", files))
		t.Logf("bench: store files=%d seconds=%.2f filesPerSecond=%.1f", files, took.Seconds(), float64(files)/took.Seconds())
		if files == defaultBenchFiles && took >= smallFilesLimit {
			t.Errorf("%d files took %v, want less than %v", files, took, smallFilesLimit)
		}
	})
	t.Run("large file", func(t *testing.T) {
		took := benchStore(t, server, fmt.Sprintf("largeFile(%d)", size))
		t.Logf("bench: store mib=%d seconds=%.2f mibPerSecond=%.1f", size, took.Seconds(), float64(size)/took.Seconds())
	})
}

// benchVariant is one way of a transfer that is measured.
type benchVariant struct {
	name string
	// framesPerRead is that of the sending browser, 0 when the browser receives.
	framesPerRead int
}

// benchTransfer moves one new file between a new browser and a new Go engine and
// returns the time from its pull until its receiver has stored it.
func benchTransfer(t *testing.T, server *enginetest.Server, variant benchVariant, size int64) time.Duration {
	t.Helper()
	b := enginetest.NewProfile(t).Start(t)
	p := newEnginePair(t, b, server)
	p.connect(false)
	if variant.framesPerRead == 0 {
		return benchReceive(t, b, p, size)
	}
	return benchSend(t, p, variant.framesPerRead, size)
}

func benchReceive(t *testing.T, b *enginetest.Browser, p enginePair, size int64) time.Duration {
	t.Helper()
	own := p.peer.addGenerated("go.bin", size, goSeed)
	p.page.Wait(t, `tab.offers("go.bin").every(Boolean)`)
	pulled := time.Now()
	p.page.run(`tab.send("pull", {ids: tab.offers("go.bin")})`)
	took := p.peer.waitOwn(own.ID, transfer.StateDelivered).Sub(pulled)
	wantContent(t, b.Download(t).Path, size, goSeed)
	return took
}

func benchSend(t *testing.T, p enginePair, framesPerRead int, size int64) time.Duration {
	t.Helper()
	p.page.addGenerated("browser.bin", size, browserSeed)
	offer := p.peer.waitOffer("browser.bin")
	// The largest read of the page shows that the variant is what runs.
	p.page.run(fmt.Sprintf(`
		tab.sending.framesPerRead = %d;
		const {arrayBuffer} = Blob.prototype;
		globalThis.largestRead = 0;
		Blob.prototype.arrayBuffer = function () {
			globalThis.largestRead = Math.max(globalThis.largestRead, this.size);
			return arrayBuffer.call(this);
		};`, framesPerRead))
	pulled := time.Now()
	p.peer.engine.Pull(offer.ID)
	done, received := p.peer.waitReceived(offer.ID, transfer.StateDone)
	read := enginetest.Eval[int64](t, p.page.Page, `largestRead`)
	// A frame has 256 KiB with its header of 4 bytes.
	if want := min(int64(framesPerRead)<<18, size); read < want || read > want+int64(framesPerRead)*4 {
		t.Errorf("the largest read has %d bytes, want %d frames of them", read, framesPerRead)
	}
	wantContent(t, filepath.Join(p.peer.dir, filepath.FromSlash(done.SavedAs)), size, browserSeed)
	return received.Sub(pulled)
}

func median(values []time.Duration) time.Duration {
	sorted := slices.Sorted(slices.Values(values))
	middle := len(sorted) / 2
	if len(sorted)%2 == 0 {
		return (sorted[middle-1] + sorted[middle]) / 2
	}
	return sorted[middle]
}

// One file between the browser and the Go engine, one direction at a time
// (design.md D8). The variants take turns, so a change of the computer's speed
// hits all of them.
func TestBenchTransfer(t *testing.T) {
	size := benchSetting(t, "DROP_BENCH_SIZE", defaultBenchSize)
	runs := benchSetting(t, "DROP_BENCH_RUNS", defaultBenchRuns)
	server, _, _ := feedServer(t)
	variants := []benchVariant{{"receive", 0}, {"send1", 1}, {"send4", 4}}
	times := map[string][]time.Duration{}
	line := func(label, variant string, took time.Duration) string {
		return fmt.Sprintf("bench: transfer %s variant=%s mib=%d seconds=%.2f mibPerSecond=%.1f",
			label, variant, size, took.Seconds(), float64(size)/took.Seconds())
	}
	for run := range runs {
		for _, variant := range variants {
			// A subtest, so that its browser and files are gone before the next one.
			t.Run(fmt.Sprintf("%s %d", variant.name, run+1), func(t *testing.T) {
				took := benchTransfer(t, server, variant, int64(size)<<20)
				if t.Failed() {
					return
				}
				times[variant.name] = append(times[variant.name], took)
				t.Log(line(fmt.Sprintf("run=%d", run+1), variant.name, took))
			})
		}
	}
	for _, variant := range variants {
		if values := times[variant.name]; len(values) > 0 {
			t.Log(line(fmt.Sprintf("median runs=%d", len(values)), variant.name, median(values)))
		}
	}
}
