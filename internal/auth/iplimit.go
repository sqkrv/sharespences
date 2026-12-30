package auth

import (
	"net/netip"
	"sync"
	"time"
)

const (
	ipRequests = 10
	ipWindow   = time.Hour
	// Past this many addresses, finished windows are dropped before a new one
	// is added.
	ipSweep = 10_000
)

const ErrIPLimit Refusal = "Слишком много запросов. Попробуй позже."

// IPLimit counts, per client address, the requests that send a letter or tell
// whether an account exists. It lives in memory: one process serves the app,
// and a restart may forgive the count.
type IPLimit struct {
	mu   sync.Mutex
	seen map[netip.Prefix]ipCount
}

type ipCount struct {
	n     int
	until time.Time
}

func (l *IPLimit) Allow(ip netip.Addr, now time.Time) error {
	if !ip.IsValid() {
		return nil
	}
	ip = ip.Unmap()
	bits := 32
	if ip.Is6() {
		// One subscriber gets a whole /64.
		bits = 64
	}
	key := netip.PrefixFrom(ip.WithZone(""), bits).Masked()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[netip.Prefix]ipCount{}
	}
	c, found := l.seen[key]
	if !found || !now.Before(c.until) {
		if len(l.seen) >= ipSweep {
			for k, v := range l.seen {
				if !now.Before(v.until) {
					delete(l.seen, k)
				}
			}
		}
		c = ipCount{until: now.Add(ipWindow)}
	}
	if c.n >= ipRequests {
		return ErrIPLimit
	}
	c.n++
	l.seen[key] = c
	return nil
}
