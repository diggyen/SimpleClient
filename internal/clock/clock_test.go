package clock

import (
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// timeServer answers as an NTP server whose clock is off ahead of ours.
func timeServer(t *testing.T, off time.Duration, spoil func([]byte)) string {
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		b := make([]byte, 100)
		for {
			_, from, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			a := make([]byte, 48)
			a[0], a[1] = 4<<3|4, 2
			copy(a[24:32], b[40:48])
			at := time.Now().Add(off)
			binary.BigEndian.PutUint32(a[40:], uint32(at.Unix()+ntpEpoch))
			binary.BigEndian.PutUint32(a[44:], uint32(int64(at.Nanosecond())<<32/int64(time.Second)))
			if spoil != nil {
				spoil(a)
			}
			_, _ = c.WriteTo(a, from)
		}
	}()
	return c.LocalAddr().String()
}

func reset(t *testing.T, b time.Time, srv ...string) (system, chip *time.Time) {
	system, chip = new(time.Time), new(time.Time)
	was, wasBuilt := servers, built
	servers, built = srv, func() time.Time { return b }
	offset, synced, found = 0, false, 0
	setSystem = func(x time.Time) error { *system = x; return nil }
	setChip = func(x time.Time) error { *chip = x; return nil }
	t.Cleanup(func() {
		servers, built, offset, synced, found = was, wasBuilt, 0, false, 0
		setSystem, setChip = setSystemClock, setClockChip
	})
	return
}

func near(t *testing.T, what string, got, want time.Time) {
	t.Helper()
	if got.Sub(want).Abs() > 2*time.Second {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

const months = 59 * 24 * time.Hour

func TestBehind(t *testing.T) {
	system, chip := reset(t, time.Time{}, timeServer(t, months, nil))
	if err := Ensure(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	want := time.Now().Add(months)
	near(t, "Now", Now(), want)
	near(t, "chip", *chip, want)
	if apply(func() bool { return false }) || !system.IsZero() {
		t.Error("the system clock was set in a session")
	}
	if !apply(func() bool { return true }) {
		t.Error("not applied when idle")
	}
	near(t, "system", *system, want)
	if ok, off := Status(); !ok || (off-months).Abs() > time.Second {
		t.Errorf("Status: %v %v", ok, off)
	}
}

func TestRightClockIsLeftAlone(t *testing.T) {
	system, chip := reset(t, time.Time{}, timeServer(t, 300*time.Millisecond, nil))
	if err := Sync(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	apply(func() bool { return true })
	if !system.IsZero() || !chip.IsZero() {
		t.Error("a right clock was set")
	}
}

func TestBadAnswersFallBackToTheWeb(t *testing.T) {
	web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", time.Now().Add(months).UTC().Format(http.TimeFormat))
	}))
	defer web.Close()
	reset(t, time.Now().Add(months/2), // built after what the first server says
		timeServer(t, 0, nil),
		timeServer(t, months, func(a []byte) { a[30] ^= 1 }), // not our question
		timeServer(t, months, func(a []byte) { a[1] = 0 }),   // go away
		timeServer(t, months, func(a []byte) { a[0] |= 3 << 6 }))
	if err := Sync(context.Background(), ""); err == nil {
		t.Fatal("a bad answer was taken")
	}
	near(t, "Now before", Now(), time.Now().Add(months/2))
	if err := Sync(context.Background(), web.URL); err != nil {
		t.Fatal(err)
	}
	near(t, "Now", Now(), time.Now().Add(months))
}

func TestAfter2036(t *testing.T) {
	b := make([]byte, 48)
	b[0], b[1] = 4<<3|4, 1
	want := time.Date(2040, 1, 2, 3, 4, 5, 0, time.UTC)
	binary.BigEndian.PutUint32(b[40:], uint32(want.Unix()+ntpEpoch))
	now := time.Now()
	off, err := parseNTP(b, make([]byte, 8), now, 0)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "2040", now.Add(off), want)
}
