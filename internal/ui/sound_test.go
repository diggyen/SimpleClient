package ui

import (
	"errors"
	"image"
	"testing"
	"time"

	"github.com/diggyen/SimpleClient/internal/audio"
	"github.com/diggyen/SimpleClient/internal/bootenv"
	"github.com/diggyen/SimpleClient/internal/inputdev"
)

var (
	sampleOutputs = []audio.Device{
		{Card: 0, Dev: 0, CardID: "PCH", Name: "ALC662 rev3 Analog", Playback: true},
		{Card: 0, Dev: 3, CardID: "PCH", Name: "HDMI 0", Kind: audio.KindHDMI, Playback: true, Monitor: true},
	}
	sampleJacks = []audio.Jack{{Name: "HDA Intel PCH Line Out", Plugged: true}, {Name: "HDA Intel PCH Front Headphone"}}
)

// fakeSound stands in for the sound hardware and the setting.
func fakeSound(t *testing.T, saved string, testErr error) (played, kept chan string) {
	t.Helper()
	o, j, c, s, p, a := soundOutputs, soundJacks, soundChoice, soundSave, soundTest, soundAuto
	t.Cleanup(func() { soundOutputs, soundJacks, soundChoice, soundSave, soundTest, soundAuto = o, j, c, s, p, a })
	played, kept = make(chan string, 1), make(chan string, 1)
	soundOutputs = func() []audio.Device { return sampleOutputs }
	soundJacks = func() []audio.Jack { return sampleJacks }
	soundChoice = func() string { return saved }
	soundSave = func(key string, installed bool) (bool, error) {
		if !installed {
			t.Error("saved as on a live kiosk")
		}
		kept <- key
		return true, nil
	}
	soundTest = func(d audio.Device) error { played <- d.Key(); return testErr }
	soundAuto = func() (audio.Device, bool) { return sampleOutputs[1], true }
	return played, kept
}

func soundUI() *UIState {
	return &UIState{Screen: ScreenDiscovery, Boot: bootenv.Boot{Slot: "A"}}
}

func press(state *UIState, key int) {
	state.Mu.Lock()
	defer state.Mu.Unlock()
	handleSoundKey(inputdev.InputEvent{Type: inputdev.EvKey, KeyCode: key, Pressed: true}, state)
}

func TestSound_TestsAndKeepsAnOutput(t *testing.T) {
	played, kept := fakeSound(t, "", nil)
	state := soundUI()
	openSound(state)
	if state.Screen != ScreenSound || state.Sound.Sel != 0 {
		t.Fatalf("screen %v, row %d", state.Screen, state.Sound.Sel)
	}
	press(state, inputdev.KeyF5)
	expectString(t, played, "PCH:3", "played on") // what automatic picks
	waitTest(t, state)
	press(state, inputdev.KeyDown)
	press(state, inputdev.KeyF5)
	expectString(t, played, "PCH:0", "played on")
	waitTest(t, state)
	press(state, inputdev.KeyEnter)
	expectString(t, kept, "PCH:0", "kept")
	if state.Screen != ScreenDiscovery {
		t.Errorf("still on screen %v", state.Screen)
	}
}

func waitTest(t *testing.T, state *UIState) {
	t.Helper()
	for range 200 {
		state.Mu.Lock()
		done := !state.Sound.Testing
		state.Mu.Unlock()
		if done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the test sound never ended")
}

func TestSound_KeptChoiceAndFailure(t *testing.T) {
	played, kept := fakeSound(t, "PCH:3", errors.New("device busy"))
	state := soundUI()
	openSound(state)
	if state.Sound.Sel != 2 {
		t.Fatalf("opened on row %d, want the output kept", state.Sound.Sel)
	}
	press(state, inputdev.KeyF5)
	expectString(t, played, "PCH:3", "played on")
	waitTest(t, state)
	if state.Sound.Err != "device busy" || state.Sound.Tested {
		t.Errorf("a failed test shows %q", state.Sound.Err)
	}
	press(state, inputdev.KeyEnter)
	neverString(t, kept, "kept unchanged choice")
}

func TestSound_Mouse(t *testing.T) {
	played, _ := fakeSound(t, "", nil)
	for _, screen := range []image.Rectangle{image.Rect(0, 0, 640, 480), image.Rect(0, 0, 1024, 768)} {
		state := soundUI()
		openSound(state)
		l := layoutSound(screen, state)
		if !l.Box.In(screen) {
			t.Fatalf("%v: dialog %v off the screen", screen, l.Box)
		}
		for _, k := range l.Keys {
			if !k.In(l.Box) {
				t.Errorf("%v: hint %v outside the dialog", screen, k)
			}
		}
		state.Mu.Lock()
		handleSoundClick(state, screen, l.Rows[1].Min.Add(image.Pt(5, 5)))
		handleSoundClick(state, screen, l.Keys[1].Min.Add(image.Pt(2, 2)))
		state.Mu.Unlock()
		expectString(t, played, "PCH:0", "played on")
		waitTest(t, state)
	}
}
