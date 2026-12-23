package ui

import (
	"image"
	"strings"

	"github.com/diggyen/SimpleClient/internal/i18n"
)

const (
	soundRows  = 7 // outputs shown at once
	soundMaxTx = 6 // lines of text above the list at most
)

// soundLayout places the sound dialog; drawing and the mouse share it.
type soundLayout struct {
	Box, Header image.Rectangle
	X, W, TextY int
	Lines       []string
	Rows        []image.Rectangle
	First       int // the row the first of Rows shows
	Hints       [][2]string
	Keys        []image.Rectangle // where each of Hints is
}

func layoutSound(screen image.Rectangle, state *UIState) soundLayout {
	d := &state.Sound
	w := min(displayW, screen.Dx()-2*padding)
	l := soundLayout{W: w - 2*modalPad}
	cols := l.W / CharW

	text := i18n.T(i18n.SoundNote)
	if len(d.Outputs) == 0 {
		text = i18n.T(i18n.SoundNone)
	}
	l.Lines = wrapText(text, cols)
	if len(d.Jacks) > 0 {
		var in []string
		for _, j := range d.Jacks {
			if j.Plugged {
				in = append(in, j.Name)
			}
		}
		jacks := i18n.T(i18n.SoundNoPlug)
		if len(in) > 0 {
			jacks = i18n.Tf(i18n.SoundPlugged, strings.Join(in, ", "))
		}
		l.Lines = append(l.Lines, wrapText(jacks, cols)...)
	}
	switch {
	case d.Testing:
		l.Lines = append(l.Lines, wrapText(i18n.T(i18n.SoundTesting), cols)...)
	case d.Err != "":
		l.Lines = append(l.Lines, wrapText(i18n.Tf(i18n.SoundFailed, d.Err), cols)...)
	case d.Tested:
		l.Lines = append(l.Lines, wrapText(i18n.T(i18n.SoundTested), cols)...)
	}
	// What the test did is the last to go.
	if n := len(l.Lines); n > soundMaxTx {
		l.Lines = l.Lines[n-soundMaxTx:]
	}

	rows := min(soundRows, d.rows())
	h := cardHeader + modalPad + soundMaxTx*displayLineH + modalPad +
		rows*displayRowH + modalPad + CharH + 8 + modalPad
	l.Box = image.Rect(0, 0, w, h).
		Add(image.Pt(screen.Min.X+(screen.Dx()-w)/2, screen.Min.Y+(screen.Dy()-h)/2))
	l.Header = image.Rect(l.Box.Min.X, l.Box.Min.Y, l.Box.Max.X, l.Box.Min.Y+cardHeader)
	l.X = l.Box.Min.X + modalPad
	l.TextY = l.Header.Max.Y + modalPad

	// Room for every line is kept, so the list does not move under the mouse
	// as a test begins and ends.
	y := l.TextY + soundMaxTx*displayLineH + modalPad
	if d.Sel >= rows {
		l.First = d.Sel - rows + 1
	}
	for range rows {
		l.Rows = append(l.Rows, image.Rect(l.X, y, l.X+l.W, y+displayRowH-4))
		y += displayRowH
	}

	l.Hints = [][2]string{
		{"↑↓", i18n.T(i18n.HintSelect)},
		{"F5", i18n.T(i18n.ButtonTest)},
		{"Enter", i18n.T(i18n.ButtonKeepSound)},
		{"Esc", i18n.T(i18n.ButtonCancel)},
	}
	x, ky := l.X, l.Box.Max.Y-modalPad-CharH-8
	for _, k := range l.Hints {
		// As drawInstallKeys draws them.
		kw := TextWidth(k[0], false) + 10 + 7 + TextWidth(k[1], false)
		l.Keys = append(l.Keys, image.Rect(x, ky, x+kw, ky+CharH+8))
		x += kw + 22
	}
	return l
}

// renderSound draws the dialog over the server list.
func renderSound(img *image.RGBA, state *UIState) {
	d := &state.Sound
	l := layoutSound(img.Bounds(), state)

	FillRectBlend(img, img.Bounds(), ColorOverlay)
	DrawPanel(img, l.Box, ColorPanel, ColorAccent)
	drawDialogHeader(img, l.Header, i18n.T(i18n.SoundTitle), "")

	y := l.TextY
	for _, line := range l.Lines {
		DrawText(img, l.X, y, line, ColorText)
		y += displayLineH
	}
	for i, row := range l.Rows {
		c := l.First + i
		if c == d.Sel {
			FillNotched(img, row, ColorSelected)
			FillRect(img, image.Rect(row.Min.X+2, row.Min.Y+2, row.Min.X+5, row.Max.Y-2), ColorAccent)
		}
		label, key, note := i18n.T(i18n.SoundAuto), "", ""
		if c > 0 {
			o := d.Outputs[c-1]
			label, key = o.Kind.String(), o.Key()
			if o.Name != "" && o.Name != label {
				label += buildSep + o.Name
			}
			if o.Monitor {
				note = i18n.T(i18n.SoundMonitor)
			}
		}
		if key == d.Saved {
			if note != "" {
				note += buildSep
			}
			note += i18n.T(i18n.DisplaySaved)
		}
		ty := row.Min.Y + (row.Dy()-CharH)/2
		room := (row.Dx() - 14 - 16 - 10 - TextWidth(note, false)) / CharW
		if r := []rune(label); len(r) > room {
			label = string(r[:max(room, 0)])
		}
		DrawText(img, row.Min.X+14, ty, label, ColorText)
		DrawText(img, row.Min.X+14+TextWidth(label, false)+16, ty, note, ColorDim)
	}
	drawInstallKeys(img, l.X, l.Keys[0].Min.Y, l.Hints)
}
