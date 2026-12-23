package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevices(t *testing.T) {
	oR, oL, oM, oP := sysRoot, kernelLog, hasModule, driverPause
	t.Cleanup(func() { sysRoot, kernelLog, hasModule, driverPause = oR, oL, oM, oP })
	sysRoot, driverPause = t.TempDir(), 0
	pci := func(addr, class, driver string) {
		d := filepath.Join(sysRoot, "bus/pci/devices", addr)
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "class"), []byte(class), 0o644)
		_ = os.WriteFile(filepath.Join(d, "modalias"), []byte("pci:"+addr), 0o644)
		if driver != "" {
			p := filepath.Join(sysRoot, "bus/pci/drivers", driver)
			_ = os.MkdirAll(p, 0o755)
			_ = os.Symlink(p, filepath.Join(d, "driver"))
		}
	}
	pci("0000:00:02.0", "0x030000", "")
	pci("0000:00:1f.3", "0x040300", "snd_hda_intel")
	pci("0000:01:00.0", "0x020000", "")
	pci("0000:02:00.0", "0x028000", "")
	pci("0000:00:00.0", "0x060000", "")
	pci("0000:00:17.0", "0x010601", "ahci")
	kernelLog = func() []string { return []string{"[1] r8169 0000:01:00.0: firmware failed", "[2] other"} }
	hasModule = func(a string) bool { return strings.Contains(a, "01:00.0") }

	got := map[string]device{}
	for _, d := range devices(true) {
		got[d.ID] = d
	}
	for id, want := range map[string]string{"pci 0000:00:02.0": devSafe, "pci 0000:00:1f.3": devWorks,
		"pci 0000:01:00.0": devNotTaken, "pci 0000:02:00.0": devMissing, "pci 0000:00:00.0": devNone} {
		if got[id].Status != want {
			t.Errorf("%s is %q, want %q", id, got[id].Status, want)
		}
	}
	if l := got["pci 0000:01:00.0"].Log; len(l) != 1 || !strings.Contains(l[0], "firmware") {
		t.Errorf("log %v", l)
	}
	if _, err := restartDriver("pci 0000:00:1f.3", true, false); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(filepath.Join(sysRoot, "bus/pci/drivers/snd_hda_intel/bind")); string(b) != "0000:00:1f.3" {
		t.Errorf("bound %q", b)
	}
	if _, err := restartDriver("pci 0000:00:1f.3", true, true); err == nil {
		t.Error("the sound card of a session was restarted")
	}
	for _, id := range []string{"pci 0000:00:17.0", "pci 0000:00:02.0", "pci ../../x", ""} {
		if _, err := restartDriver(id, true, false); err == nil {
			t.Errorf("%q was restarted", id)
		}
	}
}
