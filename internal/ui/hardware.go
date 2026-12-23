package ui

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/diggyen/SimpleClient/internal/audio"
)

// sysRoot is where /sys is read from; tests point it elsewhere.
var sysRoot = "/sys"

// loadModule loads the driver for a device; tests replace it.
var loadModule = func(alias string) { _ = exec.Command("modprobe", "-q", alias).Run() }

// detectHardware has the kernel look again for what is in the machine and
// plugged into it, without a restart: devices on the PCI bus, drivers for the
// ones that have none, and the displays. The graphics card's own driver is
// not touched: it takes the screen over, which only a boot can do safely
// (graphics.retry).
func detectHardware() []string {
	put := func(path, what string) {
		if err := os.WriteFile(path, []byte(what), 0o600); err != nil {
			log.Printf("hardware: %v", err)
		}
	}
	put(filepath.Join(sysRoot, "bus/pci/rescan"), "1")
	// A driver brings up devices of its own, a sound card its codecs: twice.
	for range 2 {
		for _, bus := range []string{"pci", "usb", "hid", "hdaudio"} {
			all, _ := filepath.Glob(filepath.Join(sysRoot, "bus", bus, "devices/*"))
			for _, d := range all {
				if _, err := os.Lstat(filepath.Join(d, "driver")); err == nil {
					continue
				}
				alias := line(filepath.Join(d, "modalias"))
				if alias == "" || strings.HasPrefix(line(filepath.Join(d, "class")), "0x03") {
					continue
				}
				loadModule(alias)
			}
		}
	}
	ports, _ := filepath.Glob(filepath.Join(sysRoot, "class/drm/card*-*/status"))
	for _, p := range ports {
		put(p, "detect")
	}
	audio.InitMixer()
	return hardware()
}

// hardware lists the graphics cards, the display sockets and the sound
// outputs, a line each.
func hardware() []string {
	var out []string
	cards, _ := filepath.Glob(filepath.Join(sysRoot, "bus/pci/devices/*"))
	for _, d := range cards {
		if !strings.HasPrefix(line(filepath.Join(d, "class")), "0x03") {
			continue
		}
		driver := "-"
		if l, err := os.Readlink(filepath.Join(d, "driver")); err == nil {
			driver = filepath.Base(l)
		}
		out = append(out, fmt.Sprintf("GPU %s:%s, driver %s", strings.TrimPrefix(line(filepath.Join(d, "vendor")), "0x"),
			strings.TrimPrefix(line(filepath.Join(d, "device")), "0x"), driver))
	}
	ports, _ := filepath.Glob(filepath.Join(sysRoot, "class/drm/card*-*"))
	for _, p := range ports {
		s := filepath.Base(p) + ": " + line(filepath.Join(p, "status"))
		if strings.HasSuffix(s, ": connected") {
			edid, _ := os.ReadFile(filepath.Join(p, "edid"))
			modes := strings.Fields(line(filepath.Join(p, "modes")))
			if len(edid) == 0 {
				s += ", no EDID"
			}
			if len(modes) > 0 {
				s += ", " + modes[0]
			}
		}
		out = append(out, s)
	}
	for _, d := range soundOutputs() {
		out = append(out, "Sound "+d.String())
	}
	for _, j := range soundJacks() {
		out = append(out, fmt.Sprintf("%s: %s", j.Name, map[bool]string{true: "plugged in", false: "empty"}[j.Plugged]))
	}
	return out
}

func line(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}
