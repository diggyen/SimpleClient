package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDetectHardware(t *testing.T) {
	fakeSound(t, "", nil)
	oldRoot, oldLoad := sysRoot, loadModule
	t.Cleanup(func() { sysRoot, loadModule = oldRoot, oldLoad })
	sysRoot = t.TempDir()
	for p, s := range map[string]string{
		"bus/pci/rescan":                  "",
		"bus/pci/devices/0/class":         "0x030000\n",
		"bus/pci/devices/0/vendor":        "0x8086\n",
		"bus/pci/devices/0/device":        "0x46a6\n",
		"bus/pci/devices/0/modalias":      "pci:gpu\n",
		"bus/pci/devices/1/class":         "0x040300\n",
		"bus/pci/devices/1/modalias":      "pci:sound\n",
		"bus/pci/devices/2/modalias":      "pci:nic\n",
		"bus/pci/devices/2/driver/x":      "",
		"class/drm/card0-HDMI-A-1/status": "connected\n",
		"class/drm/card0-HDMI-A-1/modes":  "1024x768\n800x600\n",
	} {
		p = filepath.Join(sysRoot, p)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var loaded []string
	loadModule = func(a string) { loaded = append(loaded, a) }
	out := strings.Join(detectHardware(), "\n")
	if len(loaded) == 0 || loaded[0] != "pci:sound" || slices.Contains(loaded, "pci:gpu") || slices.Contains(loaded, "pci:nic") {
		t.Errorf("loaded %v", loaded)
	}
	if !strings.Contains(out, "GPU 8086:46a6, driver -") || !strings.Contains(out, "Sound plughw:0,0") {
		t.Errorf("found:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(sysRoot, "class/drm/card0-HDMI-A-1/status")); string(b) != "detect" {
		t.Errorf("the display was not asked again: %q", b)
	}
}
