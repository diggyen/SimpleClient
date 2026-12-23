package manage

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Frame types of RFC 6455.
const (
	opContinue = 0
	opText     = 1
	opBinary   = 2
	opClose    = 8
	opPing     = 9
	opPong     = 10
)

const (
	maxMessage  = 64 << 10 // a browser sends nothing larger
	writeWithin = 15 * time.Second
	pingEvery   = 20 * time.Second
	peerSilent  = 60 * time.Second
)

// conn is the server's end of a WebSocket: what the panel needs of RFC 6455,
// without extensions.
type conn struct {
	c  net.Conn
	r  *bufio.Reader
	mu sync.Mutex // one writer at a time
}

// sameOrigin reports whether a request comes from the panel's own page.
func sameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Scheme == "https" && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

func upgrade(w http.ResponseWriter, r *http.Request) (*conn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	h, ok := w.(http.Hijacker)
	if !ok || key == "" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		r.Header.Get("Sec-WebSocket-Version") != "13" {
		http.Error(w, "WebSocket only", http.StatusBadRequest)
		return nil, errors.New("manage: not a WebSocket request")
	}
	c, rw, err := h.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_ = c.SetDeadline(time.Now().Add(writeWithin))
	_, err = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n"+
		"Connection: Upgrade\r\nSec-WebSocket-Accept: "+base64.StdEncoding.EncodeToString(sum[:])+"\r\n\r\n")
	if err != nil {
		c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return &conn{c: c, r: rw.Reader}, nil
}

// write sends one message, or control frame, whole.
func (w *conn) write(op byte, p []byte) error {
	h := []byte{0x80 | op}
	switch n := len(p); {
	case n < 126:
		h = append(h, byte(n))
	case n < 1<<16:
		h = binary.BigEndian.AppendUint16(append(h, 126), uint16(n))
	default:
		h = binary.BigEndian.AppendUint64(append(h, 127), uint64(n))
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.c.SetWriteDeadline(time.Now().Add(writeWithin))
	_, err := w.c.Write(append(h, p...))
	return err
}

func (w *conn) send(kind string, m map[string]any) error {
	out := map[string]any{"type": kind}
	for k, v := range m {
		out[k] = v
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return w.write(opText, b)
}

// read returns the next text message, answering pings on the way.
func (w *conn) read() ([]byte, error) {
	var msg []byte
	var kind byte
	for {
		_ = w.c.SetReadDeadline(time.Now().Add(peerSilent))
		var h [8]byte
		if _, err := io.ReadFull(w.r, h[:2]); err != nil {
			return nil, err
		}
		fin, op, n := h[0]&0x80 != 0, h[0]&0x0f, uint64(h[1]&0x7f)
		if h[0]&0x70 != 0 || h[1]&0x80 == 0 {
			return nil, errors.New("manage: bad frame")
		}
		switch n {
		case 126:
			if _, err := io.ReadFull(w.r, h[:2]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(h[:2]))
		case 127:
			if _, err := io.ReadFull(w.r, h[:8]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(h[:8])
		}
		if n > maxMessage || uint64(len(msg))+n > maxMessage {
			return nil, errors.New("manage: message too large")
		}
		if op >= opClose && (!fin || n > 125) {
			return nil, errors.New("manage: bad control frame")
		}
		var mask [4]byte
		if _, err := io.ReadFull(w.r, mask[:]); err != nil {
			return nil, err
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(w.r, p); err != nil {
			return nil, err
		}
		for i := range p {
			p[i] ^= mask[i&3]
		}
		switch op {
		case opPing:
			if err := w.write(opPong, p); err != nil {
				return nil, err
			}
			continue
		case opPong:
			continue
		case opClose:
			_ = w.write(opClose, nil)
			return nil, io.EOF
		case opText, opBinary:
			if kind != 0 {
				return nil, errors.New("manage: message inside a message")
			}
			kind = op
		case opContinue:
			if kind == 0 {
				return nil, errors.New("manage: continuation of nothing")
			}
		default:
			return nil, errors.New("manage: unknown frame")
		}
		msg = append(msg, p...)
		if fin {
			if kind == opText {
				return msg, nil
			}
			msg, kind = nil, 0
		}
	}
}

func (w *conn) close() { _ = w.c.Close() }
