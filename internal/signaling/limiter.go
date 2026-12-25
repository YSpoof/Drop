package signaling

import (
	"net/netip"
	"slices"
	"time"
)

const (
	// failLimit failed joins within failWindow start a block.
	failLimit  = 5
	failWindow = time.Minute
	// Each further block of an address is twice the previous one, from
	// firstBlock up to maxBlock, until blockMemory passes after a block.
	firstBlock  = time.Minute
	maxBlock    = 15 * time.Minute
	blockMemory = 15 * time.Minute
)

// Limiter blocks an address that sends too many failed joins. IPv6 addresses
// count by their /64 prefix. The zero value is ready to use. A Limiter is not
// safe for concurrent use: the hub's mutex guards it.
type Limiter struct {
	entries map[netip.Prefix]*limiterEntry
}

type limiterEntry struct {
	failures     []time.Time
	blockedUntil time.Time
	blockLength  time.Duration
}

// Blocked reports whether joins from addr are refused, and for how much longer.
func (l *Limiter) Blocked(addr netip.Addr, now time.Time) (retryAfter time.Duration, blocked bool) {
	e := l.entries[limiterKey(addr)]
	if e == nil || !now.Before(e.blockedUntil) {
		return 0, false
	}
	return e.blockedUntil.Sub(now), true
}

// Fail records one failed join from addr. It does nothing while addr is
// blocked.
func (l *Limiter) Fail(addr netip.Addr, now time.Time) {
	if _, blocked := l.Blocked(addr, now); blocked {
		return
	}
	key := limiterKey(addr)
	e := l.entries[key]
	if e == nil {
		if l.entries == nil {
			l.entries = map[netip.Prefix]*limiterEntry{}
		}
		e = &limiterEntry{}
		l.entries[key] = e
	}
	e.prune(now)
	e.failures = append(e.failures, now)
	if len(e.failures) < failLimit {
		return
	}
	if e.blockLength == 0 || now.Sub(e.blockedUntil) >= blockMemory {
		e.blockLength = firstBlock
	} else {
		e.blockLength = min(2*e.blockLength, maxBlock)
	}
	e.blockedUntil = now.Add(e.blockLength)
	e.failures = nil
}

// Sweep forgets the addresses whose past no longer matters: no recent failure,
// and no block that is active or ended recently.
func (l *Limiter) Sweep(now time.Time) {
	for key, e := range l.entries {
		e.prune(now)
		if len(e.failures) == 0 && now.Sub(e.blockedUntil) > blockMemory {
			delete(l.entries, key)
		}
	}
}

// Len returns the number of addresses the limiter remembers.
func (l *Limiter) Len() int {
	return len(l.entries)
}

// prune drops the failures that left the window.
func (e *limiterEntry) prune(now time.Time) {
	e.failures = slices.DeleteFunc(e.failures, func(t time.Time) bool {
		return now.Sub(t) > failWindow
	})
}

func limiterKey(addr netip.Addr) netip.Prefix {
	addr = addr.Unmap()
	bits := 64
	if addr.Is4() {
		bits = 32
	}
	// Prefix fails only for a length the address cannot have.
	key, _ := addr.Prefix(bits)
	return key
}
