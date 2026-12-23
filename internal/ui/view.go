package ui

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/draw"
	"image/jpeg"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/diggyen/SimpleClient/internal/i18n"
	"github.com/diggyen/SimpleClient/internal/manage"
	"github.com/diggyen/SimpleClient/internal/rdp"
)

const (
	viewEvery   = 250 * time.Millisecond
	viewWidth   = 1600 // pictures are no wider, unless asked for
	viewQuality = 60
)

// injector is the part of the input reader a viewer with control drives.
type injector interface {
	Pointer(x, y int) bool
	Button(button int, down bool) bool
	Wheel(notches int) bool
	Key(code int, down bool) bool
	MousePos() (int, int)
}

// engineView is what a session has to offer for it to be viewed.
type engineView interface {
	Snapshot() (*image.RGBA, image.Point, error)
	Notice(img *image.RGBA) error
}

// view is someone looking at the kiosk's screen from the panel. No picture is
// taken before the notice that says so is on the screen.
type view struct {
	v       *manage.Visitor
	control bool
	width   int
	stop    chan struct{}
	once    sync.Once

	mu   sync.Mutex
	at   image.Rectangle // what the pictures show, on the screen
	keys map[int]bool    // held down by the viewer
	btns map[int]bool
}

func (w *view) end() { w.once.Do(func() { close(w.stop) }) }

// noticeText is what the kiosk says while it is viewed.
func noticeText(control bool) string {
	if control {
		return i18n.T(i18n.ViewControlled)
	}
	return i18n.T(i18n.ViewWatched)
}

// noticeImage is the notice, as put over a session.
func noticeImage(text string) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, TextWidth(text, false)+44, CharH+14))
	FillRect(img, img.Rect, ColorErrorBorder)
	FillRect(img, img.Rect.Inset(1), ColorErrorBG)
	FillRect(img, image.Rect(12, 7+CharH/2-4, 20, 7+CharH/2+4), ColorError)
	DrawText(img, 30, 7, text, ColorText)
	return img
}

// drawNotice draws the notice at the top of one of the kiosk's own screens.
func drawNotice(img *image.RGBA, text string) {
	n := noticeImage(text)
	at := n.Rect.Add(image.Pt(img.Rect.Min.X+max(0, (img.Rect.Dx()-n.Rect.Dx())/2), img.Rect.Min.Y))
	draw.Draw(img, at, n, image.Point{}, draw.Src)
}

// run sends pictures until the view ends, and cleans up after it.
func (w *view) run(state *UIState) {
	text := noticeText(w.control)
	log.Printf("view: %s, control %v", w.v.By, w.control)
	state.Mu.Lock()
	state.Notice, state.Dirty = text, true
	state.Mu.Unlock()

	var told engineView // the session the notice is over
	var sum uint32
	var ptr image.Point
	said := ""
	say := func(what string) {
		if what != said {
			said = what
			_ = w.v.Send("view", map[string]any{"status": what})
		}
	}
	defer func() {
		w.release(state)
		state.Mu.Lock()
		state.Notice, state.Dirty = "", true
		state.Mu.Unlock()
		if told != nil {
			_ = told.Notice(nil)
		}
		log.Printf("view: over, %s", w.v.By)
	}()

	wait := time.Duration(0)
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(wait):
		}
		began := time.Now()
		img, at, session := w.picture(state, text, &told, say)
		if img != nil {
			w.mu.Lock()
			w.at = at
			w.mu.Unlock()
			say("ok")
			if s := crc32.ChecksumIEEE(img.Pix); s != sum {
				sum = s
				b, err := encodeFrame(img, w.width)
				if err != nil || w.v.Frame(b) != nil {
					return
				}
			}
		}
		// The kiosk's own screens have the pointer in the picture; a session's
		// is the display's.
		if session && state.inject != nil {
			x, y := state.inject.MousePos()
			w.mu.Lock()
			at := w.at
			w.mu.Unlock()
			if p := image.Pt(x, y); p != ptr && !at.Empty() {
				ptr = p
				_ = w.v.Send("pointer", map[string]any{
					"x": (x - at.Min.X) * 65535 / max(1, at.Dx()-1), "y": (y - at.Min.Y) * 65535 / max(1, at.Dy()-1)})
			}
		}
		// A slow machine spends no more than half of one core on this: the
		// session comes first.
		wait = max(viewEvery-time.Since(began), time.Since(began))
	}
}

// picture is the screen as it is, and where on it the picture is; nil when
// there is none, or none newer.
func (w *view) picture(state *UIState, text string, told *engineView, say func(string)) (*image.RGBA, image.Rectangle, bool) {
	state.Mu.Lock()
	if state.Screen != ScreenSession {
		defer state.Mu.Unlock()
		if state.back == nil || state.noticeDrawn != text {
			return nil, image.Rectangle{}, false
		}
		c := image.NewRGBA(state.back.Rect)
		copy(c.Pix, state.back.Pix)
		return c, c.Rect, false
	}
	var client rdp.Session
	if state.active != nil {
		client = state.active.Client
	}
	state.Mu.Unlock()
	if client == nil {
		return nil, image.Rectangle{}, false
	}
	e, ok := client.(engineView)
	if !ok {
		// The built-in client draws straight to the framebuffer, where no
		// notice can be kept up.
		say("unavailable")
		return nil, image.Rectangle{}, false
	}
	if *told != e {
		if err := e.Notice(noticeImage(text)); err != nil {
			return nil, image.Rectangle{}, false
		}
		*told = e
	}
	img, at, err := e.Snapshot()
	if err != nil || img == nil {
		return nil, image.Rectangle{}, true
	}
	return img, img.Rect.Add(at), true
}

// encodeFrame is img as a binary message of the panel's: docs/MANAGEMENT.md.
func encodeFrame(img *image.RGBA, width int) ([]byte, error) {
	pic := shrink(img, width)
	var b bytes.Buffer
	b.Grow(256 << 10)
	var h [5]byte
	h[0] = 1
	binary.BigEndian.PutUint16(h[1:], uint16(pic.Rect.Dx()))
	binary.BigEndian.PutUint16(h[3:], uint16(pic.Rect.Dy()))
	b.Write(h[:])
	err := jpeg.Encode(&b, pic, &jpeg.Options{Quality: viewQuality})
	return b.Bytes(), err
}

// shrink averages img down to width, if it is wider, and turns it into the
// colours a JPEG is made of on the way: one pass over the picture instead of
// three, and the encoder has a quick way through those.
func shrink(img *image.RGBA, width int) *image.YCbCr {
	sw, sh := img.Rect.Dx(), img.Rect.Dy()
	dw, dh := sw, sh
	if width > 0 && sw > width {
		dw, dh = width, max(1, sh*width/sw)
	}
	out := image.NewYCbCr(image.Rect(0, 0, dw, dh), image.YCbCrSubsampleRatio420)
	// Where in a row of img each column starts, in bytes.
	xs := make([]int, dw+1)
	for x := range xs {
		xs[x] = x * sw / dw * 4
	}
	// Bands of rows, two at least so that the colour of two rows is one's.
	bands := min(runtime.NumCPU(), 4)
	var wg sync.WaitGroup
	for i := range bands {
		y0, y1 := dh*i/bands&^1, dh*(i+1)/bands&^1
		if i == bands-1 {
			y1 = dh
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for y := y0; y < y1; y++ {
				top, bottom := y*sh/dh, max((y+1)*sh/dh, y*sh/dh+1)
				yrow := out.Y[y*out.YStride:][:dw]
				chroma := y&1 == 0
				crow := y / 2 * out.CStride
				if bottom-top == 1 && sw == dw {
					row := img.Pix[top*img.Stride:][:sw*4]
					for x := range yrow {
						r, g, b := int32(row[x*4]), int32(row[x*4+1]), int32(row[x*4+2])
						yrow[x] = uint8((19595*r + 38470*g + 7471*b + 1<<15) >> 16)
						if chroma && x&1 == 0 {
							out.Cb[crow+x/2], out.Cr[crow+x/2] = cbcr(r, g, b)
						}
					}
					continue
				}
				for x := range yrow {
					from, to := xs[x], xs[x+1]
					var r, g, b, n int32
					for sy := top; sy < bottom; sy++ {
						row := img.Pix[sy*img.Stride+from : sy*img.Stride+to]
						for i := 0; i+3 < len(row); i += 4 {
							r, g, b, n = r+int32(row[i]), g+int32(row[i+1]), b+int32(row[i+2]), n+1
						}
					}
					if n > 1 {
						r, g, b = r/n, g/n, b/n
					}
					yrow[x] = uint8((19595*r + 38470*g + 7471*b + 1<<15) >> 16)
					if chroma && x&1 == 0 {
						out.Cb[crow+x/2], out.Cr[crow+x/2] = cbcr(r, g, b)
					}
				}
			}
		}()
	}
	wg.Wait()
	return out
}

func cbcr(r, g, b int32) (uint8, uint8) {
	cb := (-11056*r - 21712*g + 32768*b + 257<<15) >> 16
	cr := (32768*r - 27440*g - 5328*b + 257<<15) >> 16
	return uint8(min(max(cb, 0), 255)), uint8(min(max(cr, 0), 255))
}

// input is the viewer's mouse or keyboard, dropped without control.
func (w *view) input(state *UIState, raw json.RawMessage) {
	in := state.inject
	if !w.control || in == nil {
		return
	}
	select {
	case <-w.stop:
		return
	default:
	}
	var m struct {
		Kind                        string
		X, Y, Button, Notches, Code int
		Down                        bool
	}
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	w.mu.Lock()
	at := w.at
	w.mu.Unlock()
	point := func() bool {
		if at.Empty() || m.X < 0 || m.X > 65535 || m.Y < 0 || m.Y > 65535 {
			return false
		}
		in.Pointer(at.Min.X+m.X*(at.Dx()-1)/65535, at.Min.Y+m.Y*(at.Dy()-1)/65535)
		return true
	}
	switch m.Kind {
	case "move":
		point()
	case "button":
		if m.Button >= 1 && m.Button <= 3 && point() {
			w.hold(&w.btns, m.Button, m.Down)
			in.Button(m.Button, m.Down)
		}
	case "wheel":
		in.Wheel(clampInt(m.Notches, -10, 10))
	case "key":
		if m.Code >= 1 && m.Code <= 248 {
			w.hold(&w.keys, m.Code, m.Down)
			in.Key(m.Code, m.Down)
		}
	}
}

func (w *view) hold(set *map[int]bool, k int, down bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if *set == nil {
		*set = map[int]bool{}
	}
	if down {
		(*set)[k] = true
	} else {
		delete(*set, k)
	}
}

// release lets go of what the viewer still held when the view ended: a key
// left down would repeat in the session for good.
func (w *view) release(state *UIState) {
	w.mu.Lock()
	keys, btns := w.keys, w.btns
	w.keys, w.btns = nil, nil
	w.mu.Unlock()
	for k := range keys {
		state.inject.Key(k, false)
	}
	for b := range btns {
		state.inject.Button(b, false)
	}
}
