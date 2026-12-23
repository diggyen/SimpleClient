package rdp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"time"
)

// Where the engine and the kiosk hand pictures to each other (sc-rdp.c).
var (
	shotPath   = "/run/sc-shot"
	noticePath = "/run/sc-notice"
)

// viewWait bounds the wait for the engine's answer.
const viewWait = 3 * time.Second

var errEngineView = errors.New("rdp: the session engine did not answer")

// Snapshot is a picture of the session and its place on the screen, or nil if
// nothing has been drawn since the last one.
func (e *Engine) Snapshot() (*image.RGBA, image.Point, error) {
	e.viewMu.Lock()
	defer e.viewMu.Unlock()
	select {
	case <-e.shots: // an answer that came too late
	default:
	}
	e.write("s\n")
	var s [4]int
	select {
	case s = <-e.shots:
	case <-e.done:
		return nil, image.Point{}, errEngineView
	case <-time.After(viewWait):
		return nil, image.Point{}, errEngineView
	}
	w, h := s[0], s[1]
	if w <= 0 || h <= 0 {
		return nil, image.Point{}, nil
	}
	b, err := os.ReadFile(shotPath)
	if err != nil {
		return nil, image.Point{}, err
	}
	if len(b) != w*h*4 {
		return nil, image.Point{}, errEngineView
	}
	for i := 0; i < len(b); i += 4 { // BGRX to RGBA
		b[i], b[i+2], b[i+3] = b[i+2], b[i], 0xff
	}
	return &image.RGBA{Pix: b, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}, image.Pt(s[2], s[3]), nil
}

// Notice keeps img over the session, whatever the remote desktop draws, until
// it is called with nil. It returns once the engine has it.
func (e *Engine) Notice(img *image.RGBA) error {
	e.viewMu.Lock()
	defer e.viewMu.Unlock()
	select {
	case <-e.notices:
	default:
	}
	if img == nil {
		e.write("n 0 0\n")
		return nil
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	b := make([]byte, 0, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.RGBAAt(img.Rect.Min.X+x, img.Rect.Min.Y+y)
			b = binary.LittleEndian.AppendUint32(b, uint32(c.R)<<16|uint32(c.G)<<8|uint32(c.B))
		}
	}
	if err := os.WriteFile(noticePath, b, 0o600); err != nil {
		return err
	}
	e.write(fmt.Sprintf("n %d %d\n", w, h))
	select {
	case ok := <-e.notices:
		if ok {
			return nil
		}
	case <-e.done:
	case <-time.After(viewWait):
	}
	return errEngineView
}
