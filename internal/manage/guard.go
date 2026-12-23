package manage

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	maxWrong = 5
	banFor   = 15 * time.Minute
)

// guard says who may try: only the networks allowed, and no one who has just
// got the password wrong five times. The panel and SSH share it.
type guard struct {
	mu    sync.Mutex
	allow []netip.Prefix
	wrong map[netip.Addr]*strikes
	now   func() time.Time
	own   func() []netip.Prefix
}

type strikes struct {
	n     int
	until time.Time
	last  time.Time
}

func newGuard() *guard {
	return &guard{wrong: map[netip.Addr]*strikes{}, now: time.Now, own: ownNetworks}
}

func (g *guard) set(allow []netip.Prefix) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.allow = allow
}

// admits reports whether an address may connect at all.
func (g *guard) admits(a netip.Addr) bool {
	a = a.Unmap()
	g.mu.Lock()
	s := g.wrong[a]
	banned := s != nil && g.now().Before(s.until)
	allow := g.allow
	g.mu.Unlock()
	if banned {
		return false
	}
	if a.IsLoopback() {
		return true
	}
	for _, p := range allow {
		if p.Contains(a) {
			return true
		}
	}
	for _, p := range g.own() {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// failed counts a wrong password, and reports whether it was one too many.
func (g *guard) failed(a netip.Addr) bool {
	a = a.Unmap()
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	for k, s := range g.wrong { // forget the old ones
		if now.Sub(s.last) > banFor && now.After(s.until) {
			delete(g.wrong, k)
		}
	}
	s := g.wrong[a]
	if s == nil {
		s = &strikes{}
		g.wrong[a] = s
	}
	s.n++
	s.last = now
	if s.n >= maxWrong {
		s.n, s.until = 0, now.Add(banFor)
		return true
	}
	return false
}

func (g *guard) passed(a netip.Addr) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.wrong, a.Unmap())
}

// ownNetworks is the networks the kiosk is on.
func ownNetworks() []netip.Prefix {
	addrs, _ := net.InterfaceAddrs()
	var out []netip.Prefix
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if p, err := netip.ParsePrefix(n.String()); err == nil && p.Addr().Is4() {
				out = append(out, p.Masked())
			}
		}
	}
	return out
}

func remoteAddr(a net.Addr) netip.Addr {
	p, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.Addr{}
	}
	return p.Addr().Unmap()
}

// guarded is a listener that hangs up on whoever the guard does not admit,
// before a byte of TLS or SSH is spoken.
type guarded struct {
	net.Listener
	g *guard
}

func (l guarded) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.g.admits(remoteAddr(c.RemoteAddr())) {
			return c, nil
		}
		c.Close()
	}
}
