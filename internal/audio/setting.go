package audio

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/diggyen/SimpleClient/internal/bootenv"
)

// RunPath holds the sound output chosen at the kiosk (F12); /init writes it at
// boot from where it is kept, as it does the startup server (autoconnect).
var RunPath = "/run/sc-sound"

// dataPath is where an installed kiosk keeps the choice; efiName is where a
// kiosk running from a USB stick keeps it, on the stick.
var (
	dataPath = "/data/simpleclient/sound"
	efiName  = "simpleclient/sound"
)

// choiceMu guards the choice's file: the UI saves it while a session's sound
// asks for it.
var choiceMu sync.Mutex

// Key names an output for the setting: the card's id, which unlike its number
// does not depend on the order the cards were found in, and the PCM on it.
func (d Device) Key() string { return fmt.Sprintf("%s:%d", d.CardID, d.Dev) }

// Choice is the Key of the output chosen, "" for the automatic choice.
func Choice() string {
	choiceMu.Lock()
	defer choiceMu.Unlock()
	b, err := os.ReadFile(RunPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "output="); ok {
			return v
		}
	}
	return ""
}

// SaveChoice puts the output with the Key key in effect, "" for the automatic
// choice, and keeps it for the next boot where it can. persisted is false on a
// kiosk booted from a CD, where it lasts until the next restart. A session
// under way keeps the output it began with.
func SaveChoice(key string, installed bool) (persisted bool, err error) {
	if strings.ContainsAny(key, "\r\n") {
		return false, errors.New("audio: bad output name")
	}
	choiceMu.Lock()
	defer choiceMu.Unlock()
	if err := putChoice(RunPath, key); err != nil {
		return false, err
	}
	if installed {
		if err := putChoice(dataPath, key); err != nil {
			return false, err
		}
		return true, nil
	}
	dev, err := bootenv.LiveDevice()
	if err != nil {
		return false, nil
	}
	err = bootenv.WithMounted(dev, "vfat", func(dir string) error {
		return putChoice(filepath.Join(dir, efiName), key)
	})
	return err == nil, nil
}

// putChoice replaces the file at path whole, so a power cut mid-write leaves
// the old choice; the automatic one is no file at all.
func putChoice(path, key string) error {
	if key == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString("output=" + key + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
