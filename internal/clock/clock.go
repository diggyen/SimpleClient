// Package clock sets the kiosk's clock from the network.
//
// The machine keeps time in its clock chip, and one whose battery has gone
// flat starts up months or years in the past, where the release server's
// certificate is not valid yet and no update can be fetched. So the time is
// asked for: from a time server (SNTP), or, on a network that lets no NTP out,
// from the Date a web server puts on its answer.
//
// Neither answer is authenticated: the certificate that would vouch for one
// cannot be checked before the time is known. What is refused is a time before
// the build's own date, which nobody can take the kiosk back beyond.
package clock

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/diggyen/SimpleClient/internal/version"
)

// servers are asked all at once, and the first good answer is taken.
var servers = []string{"time.cloudflare.com:123", "time.google.com:123", "pool.ntp.org:123"}

const (
	// close enough: less than this is not worth a jump of the clock.
	tolerance = 2 * time.Second
	// ntpWithin leaves a caller's deadline time for the web server.
	ntpWithin = 4 * time.Second
	webWithin = 8 * time.Second

	again     = 24 * time.Hour // the chip of a kiosk that is never off drifts
	firstWait = 5 * time.Second
	lastWait  = time.Hour
	idleWait  = time.Minute
)

var (
	mu      sync.Mutex
	offset  time.Duration // what the system clock is behind by, until it is set
	synced  bool
	found   time.Duration // what it was behind by when it was first asked for
	syncing sync.Mutex

	setSystem = setSystemClock
	setChip   = setClockChip
	built     = version.Built
)

// Now is the time as far as the kiosk knows it: right as soon as a server has
// said, although the system clock may still wait for a session to end, and
// never before the build itself.
func Now() time.Time {
	mu.Lock()
	t := time.Now().Add(offset)
	mu.Unlock()
	if b := built(); t.Before(b) {
		return b
	}
	return t
}

// Status is whether a server has said what time it is, and by how much the
// machine's clock was behind (negative: ahead) when it first did.
func Status() (ok bool, behind time.Duration) {
	mu.Lock()
	defer mu.Unlock()
	return synced, found
}

// Ensure asks for the time unless it is known already. web is an HTTPS
// address to take it from where no time server answers.
func Ensure(ctx context.Context, web string) error {
	if ok, _ := Status(); ok {
		return nil
	}
	return Sync(ctx, web)
}

// Sync asks for the time and records it. It does not touch the system clock;
// see Run.
func Sync(ctx context.Context, web string) error {
	syncing.Lock()
	defer syncing.Unlock()
	off, from, err := ask(ctx, web)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	if !synced {
		synced, found = true, off
	}
	offset = 0
	if off.Abs() <= tolerance {
		return nil
	}
	offset = off
	log.Printf("clock: %s behind, says %s; it is %s", off.Round(time.Second), from, time.Now().Add(off).UTC().Format(time.RFC3339))
	// The chip is set right away: it is what the next start-up reads.
	if err := setChip(time.Now().Add(off)); err != nil {
		log.Printf("clock: setting the machine's clock: %v", err)
	}
	return nil
}

// Run keeps the clock right. The system clock is set only while idle says so:
// timers of a running session may count on it.
func Run(idle func() bool, web func() string) {
	wait := firstWait
	for {
		ctx, cancel := context.WithTimeout(context.Background(), ntpWithin+webWithin)
		err := Sync(ctx, web())
		cancel()
		if err != nil {
			log.Printf("clock: %v; asking again in %s", err, wait)
			time.Sleep(wait)
			wait = min(2*wait, lastWait)
			continue
		}
		wait = firstWait
		for !apply(idle) {
			time.Sleep(idleWait)
		}
		time.Sleep(again)
	}
}

// apply sets the system clock if it is off, and reports whether that is
// settled; it is not while a session runs.
func apply(idle func() bool) bool {
	mu.Lock()
	off := offset
	mu.Unlock()
	if off == 0 {
		return true
	}
	if !idle() {
		return false
	}
	mu.Lock()
	defer mu.Unlock()
	if offset == 0 {
		return true
	}
	if err := setSystem(time.Now().Add(offset)); err != nil {
		log.Printf("clock: setting the system clock: %v", err)
		return true // Now still has it right
	}
	offset = 0
	return true
}

// ask finds out how far behind the system clock is, and from whom.
func ask(ctx context.Context, web string) (time.Duration, string, error) {
	type answer struct {
		off  time.Duration
		from string
		err  error
	}
	nctx, cancel := context.WithTimeout(ctx, ntpWithin)
	defer cancel()
	ch := make(chan answer, len(servers))
	for _, s := range servers {
		go func() {
			off, err := ntp(nctx, s)
			ch <- answer{off, s, err}
		}()
	}
	var last error
	for range servers {
		a := <-ch
		if a.err == nil {
			a.err = plausible(a.off)
		}
		if a.err == nil {
			return a.off, a.from, nil
		}
		last = a.err
	}
	if web == "" {
		return 0, "", fmt.Errorf("no time server answers (%w)", last)
	}
	off, err := date(ctx, web)
	if err == nil {
		err = plausible(off)
	}
	if err != nil {
		return 0, "", fmt.Errorf("no time server answers (%v), nor %s (%w)", last, web, err)
	}
	return off, web, nil
}

func plausible(off time.Duration) error {
	if t := time.Now().Add(off); t.Before(built()) || t.Year() >= 2100 {
		return fmt.Errorf("an impossible time, %s", t.UTC().Format(time.RFC3339))
	}
	return nil
}

// ntpEpoch is 1900 in Unix seconds, negated.
const ntpEpoch = 2208988800

// ntp asks one time server (RFC 4330).
func ntp(ctx context.Context, addr string) (time.Duration, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "udp", addr)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	if d, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(d)
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	var q [48]byte
	q[0] = 4<<3 | 3 // version 4, client
	// Our own time is of no use to the server; a number no one else can
	// know there tells its answer from a stray or forged one.
	if _, err := rand.Read(q[40:]); err != nil {
		return 0, err
	}
	sent := time.Now()
	if _, err := c.Write(q[:]); err != nil {
		return 0, err
	}
	var b [512]byte
	n, err := c.Read(b[:])
	if err != nil {
		return 0, err
	}
	now := time.Now()
	return parseNTP(b[:n], q[40:48], now, now.Sub(sent))
}

func parseNTP(b, cookie []byte, now time.Time, trip time.Duration) (time.Duration, error) {
	switch {
	case len(b) < 48 || b[0]&7 != 4 || string(b[24:32]) != string(cookie):
		return 0, errors.New("not an answer to the question")
	case b[0]>>6 == 3 || b[1] == 0 || b[1] > 15:
		return 0, errors.New("the time server does not know the time")
	}
	sec := int64(binary.BigEndian.Uint32(b[40:]))
	if sec < 1<<31 {
		sec += 1 << 32 // the count starts over in 2036
	}
	frac := int64(binary.BigEndian.Uint32(b[44:])) * int64(time.Second) >> 32
	return time.Unix(sec-ntpEpoch, frac).Add(trip / 2).Sub(now), nil
}

// date takes the time off a web server's answer. Its certificate is not
// checked — that takes the time — and nothing else of the answer is used.
func date(ctx context.Context, u string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, webWithin)
	defer cancel()
	t := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	c := &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	at, err := http.ParseTime(resp.Header.Get("Date"))
	if err != nil {
		return 0, errors.New("the answer has no date")
	}
	return at.Sub(time.Now()), nil
}
