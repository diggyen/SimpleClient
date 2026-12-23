package manage

import (
	"bufio"
	"log"
	"os"
	"sync"
)

const (
	logKept    = 500
	logLineMax = 1000
)

// Log keeps the last lines the kiosk logged, for the panel to show: the
// kiosk's own, and those of what it runs — the session engine, aplay.
type Log struct {
	mu    sync.Mutex
	lines []string
	subs  map[*Visitor]chan string
}

// CaptureLog has everything written to os.Stderr from here on pass through a
// Log on its way there. It is to be called before anything is started that
// writes to it. With secret nothing is kept. A crash is not seen: Go writes that to the file itself.
func CaptureLog(secret bool) *Log {
	l := &Log{subs: map[*Visitor]chan string{}}
	if secret {
		l.add("The log is not shown: rdpdebug writes passwords into it.")
		return l
	}
	r, w, err := os.Pipe()
	if err != nil {
		return l
	}
	real := os.Stderr
	os.Stderr = w
	log.SetOutput(w)
	go func() {
		br := bufio.NewReaderSize(r, 4096)
		var line []byte
		for {
			b, err := br.ReadSlice('\n')
			_, _ = real.Write(b)
			if len(line) < logLineMax {
				line = append(line, b...)
			}
			if err == bufio.ErrBufferFull {
				continue
			}
			if err != nil {
				return
			}
			if len(line) > logLineMax {
				line = line[:logLineMax]
			}
			l.add(string(line[:len(line)-1]))
			line = line[:0]
		}
	}()
	return l
}

func (l *Log) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) >= logKept {
		l.lines = append(l.lines[:0], l.lines[len(l.lines)-logKept+1:]...)
	}
	l.lines = append(l.lines, s)
	for _, c := range l.subs {
		select {
		case c <- s:
		default: // a page too slow for the log misses lines, not the kiosk
		}
	}
}

// Lines returns the lines kept.
func (l *Log) Lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// Follow sends v the lines kept, and then each new one until Unfollow.
func (l *Log) Follow(v *Visitor) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.subs[v] != nil {
		return
	}
	c := make(chan string, 256)
	l.subs[v] = c
	kept := append([]string(nil), l.lines...)
	go func() {
		_ = v.Send("log", map[string]any{"lines": kept})
		for s := range c {
			_ = v.Send("log", map[string]any{"lines": []string{s}})
		}
	}()
}

// Unfollow ends Follow.
func (l *Log) Unfollow(v *Visitor) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c := l.subs[v]; c != nil {
		delete(l.subs, v)
		close(c)
	}
}
