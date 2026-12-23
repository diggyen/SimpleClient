//go:build linux

// Command simpleclient is the SimpleClient kiosk entry point.
//
// It draws straight to the Linux framebuffer and reads raw evdev input — there
// is no X11 or Wayland underneath it. It is started by /init inside the
// initramfs (see build/init) and is expected to run forever; when it does exit,
// init restarts it after a short pause.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/diggyen/SimpleClient/internal/audio"
	"github.com/diggyen/SimpleClient/internal/bootenv"
	"github.com/diggyen/SimpleClient/internal/config"
	"github.com/diggyen/SimpleClient/internal/framebuffer"
	"github.com/diggyen/SimpleClient/internal/i18n"
	"github.com/diggyen/SimpleClient/internal/inputdev"
	"github.com/diggyen/SimpleClient/internal/install"
	"github.com/diggyen/SimpleClient/internal/manage"
	"github.com/diggyen/SimpleClient/internal/rdp"
	"github.com/diggyen/SimpleClient/internal/scanner"
	"github.com/diggyen/SimpleClient/internal/ui"
	"github.com/diggyen/SimpleClient/internal/update"
	"github.com/diggyen/SimpleClient/internal/usb"
)

func main() {
	// /sbin/sc-panel is a link to this binary.
	if filepath.Base(os.Args[0]) == "sc-panel" {
		os.Exit(manage.CLI(os.Args[1:]))
	}
	cfg := config.Load()
	if cfg.BootGraphics == "splash" {
		os.Exit(splash(cfg.FBDevice))
	}
	if cfg.BootGraphics != "" {
		os.Exit(bootGraphics(cfg.BootGraphics))
	}
	// What is logged from here on can be read from the management panel —
	// except the RDP handshake's, which has the password in it.
	console := os.Stderr
	klog := manage.CaptureLog(cfg.RDPDebug)
	fatal = func(msg string) { fmt.Fprint(console, msg) }
	// Language and keyboard layout are set together. Picking Türkçe from the
	// GRUB menu and then finding the keyboard still on a US keymap is the same
	// surprise as picking it with F2 and finding that, and the boot path used
	// to have the bug the F2 path does not.
	lang := cfg.Lang()
	i18n.Set(lang)
	inputdev.SetLayout(inputdev.LayoutForLanguage(string(lang)))
	rdp.Debug = cfg.RDPDebug
	if cfg.ColorDepth == 16 || cfg.ColorDepth == 24 {
		rdp.ColorDepth = cfg.ColorDepth
	}

	// The session decodes and discards megabytes of tiles a second. The heap
	// it keeps live is small, so letting it grow further between collections
	// costs a little memory and saves the collector running constantly on a
	// slow CPU, which is what showed up as stutter.
	debug.SetGCPercent(400)

	// The framebuffer is the only hard requirement: without it there is nothing
	// to draw on and no way to tell the user anything.
	dev, err := framebuffer.Open(cfg.FBDevice)
	if err != nil {
		fatalf("framebuffer: %v", err)
	}
	// With the GPU's driver the screen is the display's native mode; on 4K
	// the kiosk's screens are drawn at twice the size, pixel for pixel.
	scale := framebuffer.Scale(dev.Width(), dev.Height())
	fb := framebuffer.NewScaled(dev, scale)
	defer fb.Close()
	fmt.Fprintf(os.Stderr, "simpleclient: screen %dx%d, drawn at %dx%d\n",
		dev.Width(), dev.Height(), fb.Width(), fb.Height())

	// Explicit -kbd/-mouse (kbddev=/mousedev= on the GRUB line) pin the nodes,
	// for the one machine where autodetection picks the wrong device. Otherwise
	// every keyboard and pointer is read, including ones plugged in later.
	var input *inputdev.Reader
	if cfg.KbdDevice != "" || cfg.MouseDevice != "" {
		input, err = inputdev.New(cfg.KbdDevice, cfg.MouseDevice, fb.Width(), fb.Height())
		if err != nil {
			fatalf("input devices: %v", err)
		}
	} else {
		input = inputdev.NewAuto(fb.Width(), fb.Height())
	}
	defer input.Close()

	// Say which nodes were picked. When a kiosk comes up with a working mouse
	// and a dead keyboard there is nothing on screen to explain it, and this
	// line on the serial console is the difference between a guess and a
	// diagnosis.
	warnf("input: %v", input.Devices())

	// Sound: open every card's mixer and hand sessions a sink. It is set up even
	// with no card present, so a USB headset plugged in later just works.
	go audio.InitMixer()
	rdp.Audio = audio.NewSink(&audio.Selector{})
	for _, d := range audio.Scan() {
		warnf("sound: %s", d)
	}

	// Whether the GPU decodes the sessions' video: found out now rather than
	// at the first session, which would wait for it, and shown on screen.
	go rdp.ProbeDecoder()

	// USB drives are mounted as they are plugged in, for sessions to offer the
	// server; the stick the kiosk boots from is not one of them.
	usb.SetMediumCheck(install.IsInstallMedium)
	usb.Startup()

	scan := scanner.New(cfg.MaxWorkers, cfg.ScanTimeout)

	// GRUB marks every boot pending. Once the kiosk has been up a while this
	// boot has proven itself on this machine, and its kernel — and on a disk
	// install its system slot, an update that is in it included — are the
	// ones to keep booting. Installing to disk holds the stick for a minute,
	// and recording it then fails, so it is tried again for a while.
	boot := bootenv.Current()
	warnf("boot: slot=%q kernel=%q", boot.Slot, boot.Kernel)
	go func() {
		time.Sleep(provenAfter)
		for try := 1; ; try++ {
			retry, err := bootenv.MarkGood(boot)
			if err == nil {
				update.Kept(boot)
				if retry {
					warnf("boot: the new boot rules give the GPU its driver back; restarting into it")
					ui.RestartForDriver()
				}
				return
			}
			warnf("boot: recording a good boot failed: %v", err)
			if try == 10 {
				return
			}
			time.Sleep(30 * time.Second)
		}
	}()

	// Run never returns.
	ui.Run(fb, input, scan, cfg, klog)
}

// bootGraphics is /init's half of choosing the display driver; see
// build/init and bootenv.GraphicsTry. It runs before the kiosk and exits.
func bootGraphics(step string) int {
	boot := bootenv.Current()
	gpus := bootenv.GPUs()
	switch step {
	case "mode":
		mode := "native"
		if boot.SafeGraphics(gpus) {
			mode = "safe"
		}
		fmt.Println(mode)
		fmt.Fprintf(os.Stderr, "simpleclient: display adapters %q, %s graphics\n", gpus, mode)
		return 0
	case "try":
		if gpus == "" || !bootenv.GraphicsTry(boot, gpus) {
			return 1
		}
		return 0
	case "ok":
		if err := bootenv.GraphicsOK(boot); err != nil {
			warnf("boot: clearing the display mark failed: %v", err)
			return 1
		}
		return 0
	}
	return 2
}

// splash shows the boot splash (ui.RunSplash) on the framebuffer at path until
// it is sent SIGTERM: /init stops it before the GPU's driver takes the screen
// over, starts it again on that driver's, and stops it before the kiosk.
func splash(path string) int {
	dev, err := framebuffer.Open(path)
	if err != nil {
		warnf("splash: %v", err)
		return 1
	}
	defer dev.Close()
	fb := framebuffer.NewScaled(dev, framebuffer.Scale(dev.Width(), dev.Height()))

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	stop := make(chan struct{})
	go func() { <-sig; close(stop) }()
	ui.RunSplash(fb, stop)
	return 0
}

// provenAfter is how long the kiosk has to run before its boot counts as
// good: long enough that a driver crashing the machine shortly after start-up
// still sends the next boot to the other kernel.
const provenAfter = 20 * time.Second

func warnf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "simpleclient: warning: "+format+"\n", args...)
}

// fatal writes the last words straight to the console: through the log they
// would not get there before the exit.
var fatal = func(msg string) { fmt.Fprint(os.Stderr, msg) }

// fatalf reports a startup failure and exits non-zero. init will restart us,
// so the message needs to say enough to diagnose the loop from the console.
func fatalf(format string, args ...any) {
	fatal(fmt.Sprintf("simpleclient: fatal: "+format+"\n", args...))
	os.Exit(1)
}
