package ui

import (
	"image"
	"log"
	"time"

	"github.com/diggyen/SimpleClient/internal/audio"
	"github.com/diggyen/SimpleClient/internal/i18n"
	"github.com/diggyen/SimpleClient/internal/inputdev"
)

// SoundState is the dialog that chooses where sound goes (F12). The kiosk
// chooses by itself well enough, but it cannot tell a plain speaker from an
// empty socket on every board; here each output can be tried by ear and kept.
type SoundState struct {
	// Outputs are the endpoints that play. The rows are the automatic choice
	// and then these.
	Outputs []audio.Device
	Jacks   []audio.Jack
	Saved   string // the Key of the output kept, "" for the automatic choice
	Sel     int
	Testing bool
	Tested  bool // the last test played to its end
	Err     string

	lastClick    time.Time
	lastClickRow int
}

// The sound hardware and the setting; tests replace them.
var (
	soundOutputs = audio.Outputs
	soundJacks   = audio.Jacks
	soundChoice  = audio.Choice
	soundSave    = audio.SaveChoice
	soundTest    = audio.PlayTest
	soundAuto    = func() (audio.Device, bool) { return (&audio.Selector{}).Automatic() }
)

// openSound shows the dialog. Callers must hold state.Mu.
func openSound(state *UIState) {
	d := SoundState{Outputs: soundOutputs(), Jacks: soundJacks(), Saved: soundChoice(), lastClickRow: -1}
	for i, o := range d.Outputs {
		if o.Key() == d.Saved {
			d.Sel = i + 1
		}
	}
	state.Sound = d
	state.Transition(ScreenSound)
}

func (d *SoundState) rows() int { return len(d.Outputs) + 1 }

func (d *SoundState) move(n int) {
	d.Sel = clampInt(d.Sel+n, 0, d.rows()-1)
	d.Tested, d.Err = false, ""
}

// handleSoundKey drives the dialog. Callers must hold state.Mu.
func handleSoundKey(ev inputdev.InputEvent, state *UIState) {
	d := &state.Sound
	switch ev.KeyCode {
	case inputdev.KeyEsc:
		state.Transition(ScreenDiscovery)
	case inputdev.KeyUp:
		d.move(-1)
	case inputdev.KeyDown:
		d.move(1)
	case inputdev.KeyF5:
		soundPlay(state)
	case inputdev.KeyEnter:
		soundKeep(state)
	}
}

// handleSoundClick is the dialog's mouse: a click picks an output, a second
// one on it soon after plays the test sound there, and the key hints are
// buttons. Callers must hold state.Mu.
func handleSoundClick(state *UIState, screen image.Rectangle, pt image.Point) {
	d := &state.Sound
	l := layoutSound(screen, state)
	for i, r := range l.Keys {
		if !pt.In(r) {
			continue
		}
		switch l.Hints[i][0] {
		case "F5":
			soundPlay(state)
		case "Enter":
			soundKeep(state)
		case "Esc":
			state.Transition(ScreenDiscovery)
		}
		return
	}
	for i, r := range l.Rows {
		if !pt.In(r) {
			continue
		}
		row := l.First + i
		at := clickClock()
		double := row == d.lastClickRow && at.Sub(d.lastClick) <= doubleClick
		d.move(row - d.Sel)
		if double {
			d.lastClick = time.Time{}
			soundPlay(state)
		} else {
			d.lastClick, d.lastClickRow = at, row
		}
		return
	}
}

// soundPlay plays the test sound on the row chosen. Callers must hold
// state.Mu.
func soundPlay(state *UIState) {
	d := &state.Sound
	if d.Testing {
		return
	}
	var dev audio.Device
	if d.Sel > 0 {
		dev = d.Outputs[d.Sel-1]
	} else if a, ok := soundAuto(); ok {
		dev = a
	} else {
		return
	}
	d.Testing, d.Tested, d.Err = true, false, ""
	go func() {
		err := soundTest(dev)
		log.Printf("sound: test on %s: %v", dev, err)
		state.Mu.Lock()
		defer state.Mu.Unlock()
		state.Sound.Testing, state.Sound.Tested = false, err == nil
		if err != nil {
			state.Sound.Err = err.Error()
		}
		state.Dirty = true
	}()
}

// soundKeep keeps the row chosen for this and every boot, and closes the
// dialog. Callers must hold state.Mu.
func soundKeep(state *UIState) {
	d := &state.Sound
	key := ""
	if d.Sel > 0 {
		key = d.Outputs[d.Sel-1].Key()
	}
	installed := state.Boot.Installed()
	state.Transition(ScreenDiscovery)
	if key == d.Saved {
		return
	}
	log.Printf("sound: output %q, as chosen at the kiosk", key)
	// Keeping it may mount the stick: not under the lock.
	go func() {
		_, err := soundSave(key, installed)
		state.Mu.Lock()
		defer state.Mu.Unlock()
		if err != nil {
			log.Printf("sound: %q cannot be kept: %v", key, err)
			state.flash(i18n.Tf(i18n.DisplayFailed, err.Error()), time.Now())
		}
		state.Dirty = true
	}()
}
