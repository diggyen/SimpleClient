package audio

import (
	"path/filepath"
	"testing"
)

// The output chosen wins while it is there; gone, the automatic choice stands
// in, and the choice is still kept for when it is back.
func TestChoice(t *testing.T) {
	fakeProc(t)
	oldRun, oldData := RunPath, dataPath
	RunPath = filepath.Join(t.TempDir(), "sc-sound")
	dataPath = filepath.Join(t.TempDir(), "simpleclient", "sound")
	t.Cleanup(func() { RunPath, dataPath = oldRun, oldData })
	old := headphonesIn
	headphonesIn = func() bool { return false }
	t.Cleanup(func() { headphonesIn = old })

	var s Selector
	for _, c := range []struct{ key, want string }{
		{"PCH:0", "PCH:0"}, {"Headset:0", "PCH:3"}, {"", "PCH:3"},
	} {
		if ok, err := SaveChoice(c.key, true); err != nil || !ok {
			t.Fatalf("SaveChoice(%q) = %v, %v", c.key, ok, err)
		}
		if got := Choice(); got != c.key {
			t.Errorf("Choice() = %q, want %q", got, c.key)
		}
		if d, ok := s.Output(); !ok || d.Key() != c.want {
			t.Errorf("with %q chosen, output %q, want %q", c.key, d.Key(), c.want)
		}
	}
}
