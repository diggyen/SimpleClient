package ui

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/diggyen/SimpleClient/internal/bootenv"
)

// graphicsLive says that the GPU's driver was loaded after the boot had left
// it alone: the kernel command line goes on saying safe graphics.
const graphicsLive = "/run/sc-graphics-live"

func graphicsLoaded() bool {
	_, err := os.Stat(graphicsLive)
	return err == nil
}

// loadGraphics loads the GPU's own driver on a kiosk in safe graphics, and
// starts the kiosk's program over on it. As at boot, the attempt is marked
// first: should the driver take the machine down, the next boot knows. One
// that leaves no screen is cured by a restart.
func loadGraphics(boot bootenv.Boot) {
	gpus := bootenv.GPUs()
	log.Printf("graphics: loading the driver of %q", gpus)
	if gpus != "" {
		bootenv.GraphicsTry(boot, gpus)
	}
	for _, bus := range []string{"pci", "virtio"} {
		all, _ := filepath.Glob(filepath.Join(sysRoot, "bus", bus, "devices/*"))
		for _, d := range all {
			alias := line(filepath.Join(d, "modalias"))
			if bus == "pci" && (!strings.HasPrefix(line(filepath.Join(d, "class")), "0x03") || noDriver(d)) {
				continue
			}
			if bus == "virtio" && !strings.HasPrefix(alias, "virtio:d00000010v") {
				continue
			}
			loadModule(alias)
		}
	}
	for range 40 {
		ports, _ := filepath.Glob(filepath.Join(sysRoot, "class/drm/card*-*"))
		if _, err := os.Stat("/dev/fb0"); err == nil && len(ports) > 0 {
			if err := bootenv.RetryGraphics(boot); err != nil {
				log.Printf("graphics: %v", err)
			}
			if err := bootenv.GraphicsOK(boot); err != nil {
				log.Printf("graphics: %v", err)
			}
			_ = os.WriteFile(graphicsLive, nil, 0o600)
			log.Printf("graphics: the driver is up; starting over on it")
			time.Sleep(time.Second)
			exitKiosk()
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	log.Printf("graphics: the driver left no screen; restarting")
	restart()
}

// noDriver reports the NVIDIA cards that nouveau cannot drive; see build/init.
func noDriver(dir string) bool {
	id, err := strconv.ParseUint(strings.TrimPrefix(line(filepath.Join(dir, "device")), "0x"), 16, 32)
	return line(filepath.Join(dir, "vendor")) == "0x10de" && (err != nil || id >= 0x2680)
}
