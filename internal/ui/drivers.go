package ui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/diggyen/SimpleClient/internal/audio"
	"github.com/diggyen/SimpleClient/internal/i18n"
	"github.com/diggyen/SimpleClient/internal/rdp"
)

// What the kernel says; tests replace them.
var (
	kernelLog = func() []string {
		b, _ := exec.Command("dmesg").Output()
		return strings.Split(string(b), "\n")
	}
	// hasModule reports whether the kernel's modules have a driver for a
	// device.
	hasModule = func(alias string) bool {
		b, err := exec.Command("modprobe", "-D", alias).Output()
		return err == nil && len(strings.TrimSpace(string(b))) > 0
	}
)

// How a device stands with its driver.
const (
	devWorks    = "works"    // has one
	devNotTaken = "nottaken" // there is one, and it did not take the device
	devMissing  = "missing"  // the kernel has none
	devSafe     = "safe"     // the graphics card, left alone in safe graphics
	devNone     = "none"     // needs none: bridges, memory controllers
)

// device is one line of the panel's list of devices.
type device struct {
	ID      string   `json:"id"` // "pci 0000:00:1f.3", "usb 1-2"
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Driver  string   `json:"driver"`
	Status  string   `json:"status"`
	Restart bool     `json:"restart"` // restarting its driver is possible
	Log     []string `json:"log"`     // the kernel's last lines about it
}

var pciKinds = map[string]string{"01": "disk", "02": "network", "03": "graphics", "04": "sound",
	"05": "memory", "06": "bridge", "07": "serial", "08": "system", "0c": "bus", "0d": "wireless", "11": "signal"}

var usbKinds = map[string]string{"01": "sound", "02": "serial", "03": "input", "06": "camera", "07": "printer",
	"08": "disk", "0a": "serial", "0b": "smart card", "0e": "camera", "e0": "wireless"}

func driverOf(dir string) string {
	l, err := os.Readlink(filepath.Join(dir, "driver"))
	if err != nil {
		return ""
	}
	return filepath.Base(l)
}

// devices lists the PCI and USB devices with their drivers. safe is whether
// the kiosk left the graphics card's driver alone.
func devices(safe bool) []device {
	klog := kernelLog()
	var out []device
	all, _ := filepath.Glob(filepath.Join(sysRoot, "bus/pci/devices/*"))
	for _, p := range all {
		class := strings.TrimPrefix(line(filepath.Join(p, "class")), "0x")
		if len(class) < 2 {
			continue
		}
		addr := filepath.Base(p)
		d := device{ID: "pci " + addr, Kind: pciKinds[class[:2]], Driver: driverOf(p),
			Name: strings.TrimPrefix(line(filepath.Join(p, "vendor")), "0x") + ":" + strings.TrimPrefix(line(filepath.Join(p, "device")), "0x")}
		quiet := class[:2] == "05" || class[:2] == "06" || class[:2] == "08" || class[:2] == "11"
		d.Status = standing(d.Driver, line(filepath.Join(p, "modalias")), quiet, safe && class[:2] == "03")
		// The graphics card's driver has the screen, a disk's the settings.
		d.Restart = d.Driver != "" && class[:2] != "03" && class[:2] != "01" && class[:2] != "06"
		d.Log = about(klog, addr, d.Driver)
		out = append(out, d)
	}
	all, _ = filepath.Glob(filepath.Join(sysRoot, "bus/usb/devices/*"))
	for _, p := range all {
		name := filepath.Base(p)
		if strings.Contains(name, ":") || strings.HasPrefix(name, "usb") {
			continue // an interface, or a controller's own hub
		}
		d := device{ID: "usb " + name, Name: strings.TrimSpace(line(filepath.Join(p, "manufacturer")) + " " + line(filepath.Join(p, "product")) +
			" (" + line(filepath.Join(p, "idVendor")) + ":" + line(filepath.Join(p, "idProduct")) + ")")}
		d.Status, d.Restart = devWorks, true
		var drivers []string
		parts, _ := filepath.Glob(filepath.Join(p, name+":*"))
		for _, i := range parts {
			class := line(filepath.Join(i, "bInterfaceClass"))
			if k := usbKinds[class]; k != "" && d.Kind == "" {
				d.Kind = k
			}
			if class == "08" || class == "09" {
				d.Restart = false // a disk in use, a hub with others behind it
			}
			drv := driverOf(i)
			if drv != "" && !strings.Contains(" "+strings.Join(drivers, " ")+" ", " "+drv+" ") {
				drivers = append(drivers, drv)
			}
			if s := standing(drv, line(filepath.Join(i, "modalias")), class == "ff" || class == "fe", false); s == devNotTaken || s == devMissing {
				d.Status = s
			}
		}
		d.Driver = strings.Join(drivers, " ")
		d.Log = about(klog, "usb "+name+":", "")
		out = append(out, d)
	}
	return out
}

func standing(driver, alias string, quiet, safe bool) string {
	switch {
	case driver != "":
		return devWorks
	case safe:
		return devSafe
	case quiet:
		return devNone
	case alias != "" && hasModule(alias):
		return devNotTaken
	}
	return devMissing
}

// about picks the kernel's last lines on a device out of its log.
func about(klog []string, addr, driver string) []string {
	var out []string
	for _, l := range klog {
		if strings.Contains(l, addr) || (driver != "" && strings.Contains(l, driver+" ")) {
			if len(l) > 220 {
				l = l[:220]
			}
			out = append(out, l)
		}
	}
	if len(out) > 8 {
		out = out[len(out)-8:]
	}
	return out
}

var deviceID = regexp.MustCompile(`^(pci [0-9a-f]{4}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]|usb [0-9]+-[0-9]+(\.[0-9]+)*)$`)

// restartDriver has a device's driver let go of it and take it again, which
// is as near to pulling it out and putting it back as it gets.
func restartDriver(id string, safe, session bool) ([]device, error) {
	var d *device
	for _, o := range devices(safe) {
		if o.ID == id && deviceID.MatchString(id) {
			d = &o
			break
		}
	}
	if d == nil {
		return nil, msg(i18n.RemoteNoDevice)
	}
	if !d.Restart {
		return nil, msg(i18n.RemoteDeviceBusy)
	}
	bus, name, _ := strings.Cut(id, " ")
	restart := func() error { return restartDevice(bus, name, d.Driver) }
	var err error
	if d.Kind == "sound" {
		// The kernel lets go of a sound card only once no one has it open.
		err = rdp.WithSoundCard(session, func() error {
			defer audio.ForgetMixers()
			return restart()
		})
	} else {
		err = restart()
	}
	if d.Kind == "network" || d.Kind == "wireless" {
		// The interface is a new one: address and all.
		err = errors.Join(err, netApply())
	}
	return devices(safe), err
}

// restartDevice waits for a driver to let go of its device and take it again,
// but not for ever. One that lets go only later still gets it back.
func restartDevice(bus, name, driver string) error {
	done := make(chan error, 1)
	go func() { done <- rebind(bus, name, driver) }()
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		return msg(i18n.RemoteDeviceStuck)
	}
}

func rebind(bus, name, driver string) error {
	put := func(path, what string) error { return os.WriteFile(path, []byte(what), 0o600) }
	off, on, what := filepath.Join(sysRoot, "bus/pci/drivers", driver, "unbind"), filepath.Join(sysRoot, "bus/pci/drivers", driver, "bind"), [2]string{name, name}
	if bus == "usb" {
		off = filepath.Join(sysRoot, "bus/usb/devices", name, "authorized")
		on, what = off, [2]string{"0", "1"}
	}
	if err := put(off, what[0]); err != nil {
		return err
	}
	time.Sleep(driverPause)
	err := put(on, what[1])
	time.Sleep(driverPause)
	return err
}

var driverPause = time.Second
