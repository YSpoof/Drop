package signaling

import (
	"net/netip"
	"slices"
	"time"
)

const (
	// failLimit failed joins within failWindow start a block. For an IPv6 /48,
	// which one customer can own as a whole, the limit is siteFailLimit.
	failLimit     = 5
	siteFailLimit = 20
	failWindow    = time.Minute
	// Each further block of an address is twice the previous one, from
	// firstBlock up to maxBlock, until blockMemory passes after a block.
	firstBlock  = time.Minute
	maxBlock    = 15 * time.Minute
	blockMemory = 15 * time.Minute
)

// Limiter blocks an address that sends too many failed joins. An IPv6 address
// counts for its /64 and for its /48 prefix, each with its own limit and block,
// and is blocked while either is. The zero value is ready to use. A Limiter is not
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
	for _, g := range limiterGroups(addr) {
		if e := l.entries[g.key]; e != nil {
			retryAfter = max(retryAfter, e.blockedUntil.Sub(now))
		}
	}
	return retryAfter, retryAfter > 0
}

// Fail records one failed join from addr. It does nothing while addr is
// blocked.
func (l *Limiter) Fail(addr netip.Addr, now time.Time) {
	if _, blocked := l.Blocked(addr, now); blocked {
		return
	}
	if l.entries == nil {
		l.entries = map[netip.Prefix]*limiterEntry{}
	}
	for _, g := range limiterGroups(addr) {
		e := l.entries[g.key]
		if e == nil {
			e = &limiterEntry{}
			l.entries[g.key] = e
		}
		e.fail(now, g.limit)
	}
}

// fail records a failure and starts a block when it is the limit-th one of the
// window.
func (e *limiterEntry) fail(now time.Time, limit int) {
	e.prune(now)
	e.failures = append(e.failures, now)
	if len(e.failures) < limit {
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

// Sweep forgets the prefixes whose past no longer matters: no recent failure,
// and no block that is active or ended recently.
func (l *Limiter) Sweep(now time.Time) {
	for key, e := range l.entries {
		e.prune(now)
		if len(e.failures) == 0 && now.Sub(e.blockedUntil) > blockMemory {
			delete(l.entries, key)
		}
	}
}

// Len returns the number of prefixes the limiter remembers.
func (l *Limiter) Len() int {
	return len(l.entries)
}

// prune drops the failures that left the window.
func (e *limiterEntry) prune(now time.Time) {
	e.failures = slices.DeleteFunc(e.failures, func(t time.Time) bool {
		return now.Sub(t) > failWindow
	})
}

// limiterGroup is a prefix that failed joins count for, with its limit.
type limiterGroup struct {
	key   netip.Prefix
	limit int
}

func limiterGroups(addr netip.Addr) []limiterGroup {
	groups := []limiterGroup{{limiterKey(addr), failLimit}}
	if addr = addr.Unmap(); addr.Is6() {
		site, _ := addr.Prefix(48)
		groups = append(groups, limiterGroup{site, siteFailLimit})
	}
	return groups
}

// limiterKey returns the prefix that stands for one client: the address itself
// for IPv4, the /64 for IPv6.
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
