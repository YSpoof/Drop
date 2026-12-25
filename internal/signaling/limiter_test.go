package signaling

import (
	"fmt"
	"net/netip"
	"testing"
	"time"
)

var (
	start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	addr  = netip.MustParseAddr("198.51.100.4")
)

func failTimes(l *Limiter, a netip.Addr, now time.Time, n int) {
	for range n {
		l.Fail(a, now)
	}
}

func checkBlock(t *testing.T, l *Limiter, a netip.Addr, now time.Time, want time.Duration) {
	t.Helper()
	got, blocked := l.Blocked(a, now)
	if got != want || blocked != (want > 0) {
		t.Errorf("Blocked(%v) at +%v = %v, %v, want %v", a, now.Sub(start), got, blocked, want)
	}
}

// Requirement "Join rate limit".
func TestLimiterRate(t *testing.T) {
	tests := []struct {
		name    string
		offsets []time.Duration // of the failures
		want    time.Duration   // block left after the last one
	}{
		{"four failures", []time.Duration{0, 0, 0, 0}, 0},
		{"scenario Guessing codes", []time.Duration{0, 1, 2, 3, 4}, time.Minute},
		{"fifth at the end of the window", []time.Duration{0, 0, 0, 0, time.Minute}, time.Minute},
		{"fifth after the window", []time.Duration{0, 0, 0, 0, time.Minute + 1}, 0},
		{
			"window slides",
			[]time.Duration{0, 50 * time.Second, 55 * time.Second, 65 * time.Second, 70 * time.Second, 75 * time.Second},
			time.Minute,
		},
		{
			"spread failures",
			[]time.Duration{0, 20 * time.Second, 40 * time.Second, time.Minute, 80 * time.Second, 100 * time.Second},
			0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var l Limiter
			var now time.Time
			for _, offset := range tt.offsets {
				now = start.Add(offset)
				l.Fail(addr, now)
			}
			checkBlock(t, &l, addr, now, tt.want)
		})
	}
}

func TestLimiterIPv6Site(t *testing.T) {
	subnet := func(n int) netip.Addr {
		return netip.MustParseAddr(fmt.Sprintf("2001:db8:1:%x::1", n))
	}
	var l Limiter
	for n := range siteFailLimit {
		checkBlock(t, &l, subnet(100), start, 0)
		l.Fail(subnet(n), start)
	}
	checkBlock(t, &l, subnet(100), start, time.Minute)
	checkBlock(t, &l, netip.MustParseAddr("2001:db8:2::1"), start, 0)
	if want := siteFailLimit + 1; l.Len() != want {
		t.Errorf("Len = %d, want %d", l.Len(), want)
	}

	// The /48 and a /64 in it are blocked at once: the longer block counts. The
	// second block of the /64 starts first and lasts two minutes.
	again := start.Add(2 * time.Minute)
	single := subnet(200)
	failTimes(&l, single, again, failLimit)
	again = again.Add(time.Minute)
	failTimes(&l, single, again, failLimit)
	for n := range siteFailLimit - failLimit {
		l.Fail(subnet(n), again)
	}
	checkBlock(t, &l, single, again, 2*time.Minute)
	checkBlock(t, &l, subnet(100), again, 2*time.Minute)
	checkBlock(t, &l, single, again.Add(2*time.Minute), 0)

	l.Sweep(again.Add(time.Hour))
	if l.Len() != 0 {
		t.Errorf("Len after a sweep = %d, want 0", l.Len())
	}
}

func TestLimiterBlockEnds(t *testing.T) {
	var l Limiter
	failTimes(&l, addr, start, 5)
	checkBlock(t, &l, addr, start.Add(59*time.Second), time.Second)
	checkBlock(t, &l, addr, start.Add(time.Minute), 0)
}

func TestLimiterFailuresWhileBlocked(t *testing.T) {
	var l Limiter
	failTimes(&l, addr, start, 5)
	failTimes(&l, addr, start.Add(30*time.Second), 10)
	checkBlock(t, &l, addr, start.Add(30*time.Second), 30*time.Second)

	// They do not count after the block either.
	after := start.Add(time.Minute)
	failTimes(&l, addr, after, 4)
	checkBlock(t, &l, addr, after, 0)
	l.Fail(addr, after)
	checkBlock(t, &l, addr, after, 2*time.Minute)
}

// Scenarios "Other addresses are not affected" and "IPv6 neighbors".
func TestLimiterKeys(t *testing.T) {
	tests := []struct {
		name, failing, other string
		shared               bool
	}{
		{"scenario Other addresses are not affected", "198.51.100.4", "198.51.100.5", false},
		{"scenario IPv6 neighbors", "2001:db8:1:2::1", "2001:db8:1:2:ffff:ffff:ffff:ffff", true},
		{"different IPv6 /64", "2001:db8:1:2::1", "2001:db8:1:3::1", false},
		{"IPv4-mapped IPv6", "::ffff:198.51.100.4", "198.51.100.4", true},
		{"IPv4-mapped neighbors stay apart", "::ffff:198.51.100.4", "::ffff:198.51.100.5", false},
		{"IPv6 zone", "fe80::1%eth0", "fe80::2%wlan0", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var l Limiter
			failing, other := netip.MustParseAddr(tt.failing), netip.MustParseAddr(tt.other)
			failTimes(&l, failing, start, 3)
			want := time.Duration(0)
			if tt.shared {
				failTimes(&l, other, start, 2)
				want = time.Minute
			} else {
				failTimes(&l, failing, start, 2)
			}
			checkBlock(t, &l, failing, start, time.Minute)
			checkBlock(t, &l, other, start, want)
		})
	}
}

// Requirement "Growing blocks for repeated guessing".
func TestLimiterGrowth(t *testing.T) {
	var l Limiter
	now := start
	// Scenario "Repeated offender": the second block is 120 seconds.
	for _, want := range []time.Duration{1, 2, 4, 8, 15, 15} {
		failTimes(&l, addr, now, 5)
		checkBlock(t, &l, addr, now, want*time.Minute)
		now = now.Add(want * time.Minute)
	}
}

func TestLimiterReset(t *testing.T) {
	tests := []struct {
		name  string
		quiet time.Duration // since the end of the second block
		sweep bool
		want  time.Duration
	}{
		{"scenario Reset after a quiet period", 15 * time.Minute, false, time.Minute},
		{"reset after a sweep", 16 * time.Minute, true, time.Minute},
		{"just before the quiet period ends", 15*time.Minute - 1, false, 4 * time.Minute},
		{"a sweep keeps the block length", 15*time.Minute - 1, true, 4 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var l Limiter
			failTimes(&l, addr, start, 5)
			second := start.Add(time.Minute)
			failTimes(&l, addr, second, 5)

			now := second.Add(2*time.Minute + tt.quiet)
			if tt.sweep {
				l.Sweep(now)
			}
			failTimes(&l, addr, now, 5)
			checkBlock(t, &l, addr, now, tt.want)
		})
	}
}

func TestLimiterSweep(t *testing.T) {
	blockEnd := start.Add(time.Minute)
	tests := []struct {
		name     string
		failures int
		at       time.Time
		kept     bool
	}{
		{"recent failure", 1, start.Add(time.Minute), true},
		{"idle entry", 1, start.Add(time.Minute + 1), false},
		{"active block", 5, start.Add(30 * time.Second), true},
		{"block ended", 5, blockEnd, true},
		{"block ended 15 minutes ago", 5, blockEnd.Add(15 * time.Minute), true},
		{"block ended more than 15 minutes ago", 5, blockEnd.Add(15*time.Minute + 1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var l Limiter
			failTimes(&l, addr, start, tt.failures)
			l.Sweep(tt.at)
			if got := l.Len() == 1; got != tt.kept {
				t.Errorf("Len = %d, want kept %v", l.Len(), tt.kept)
			}
		})
	}
}

func TestLimiterSweepKeepsRecentFailureAfterQuietBlock(t *testing.T) {
	var l Limiter
	failTimes(&l, addr, start, 5)
	now := start.Add(time.Hour)
	l.Fail(addr, now)
	l.Sweep(now)
	if l.Len() != 1 {
		t.Errorf("Len = %d, want 1", l.Len())
	}
}
