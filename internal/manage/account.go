// Package manage is the kiosk's own management panel: a web page the kiosk
// serves over HTTPS, and an SSH server opened from it. See docs/MANAGEMENT.md.
package manage

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/diggyen/SimpleClient/internal/bootenv"
)

// RunPath holds the account in effect; /init writes it at boot from where it
// is kept, as it does the startup server's (autoconnect).
var RunPath = "/run/sc-panel"

var (
	dataPath = "/data/simpleclient/panel"
	efiName  = "simpleclient/panel"
)

// Account is who may manage the kiosk, and from where.
type Account struct {
	User string
	Hash string // crypt(3), SHA-512; the password itself is kept nowhere
	// Allow is the networks that may reach the panel and SSH, besides the
	// ones the kiosk itself is on.
	Allow []netip.Prefix
	// Default is the account every kiosk starts out with, still unchanged.
	// It is in the source for anyone to read: the panel says so for as long
	// as it is in use.
	Default bool
	// The ports of the panel and of the SSH server it opens.
	Panel, SSH int
}

// The account of a kiosk no one has given another.
const (
	DefaultUser     = "root"
	DefaultPassword = "116501"
	DefaultPanel    = 1166
	DefaultSSH      = 1165
)

// defaultAccount is made once: hashing takes a slow CPU a while.
var defaultAccount = sync.OnceValue(func() Account {
	h, err := hashPassword(DefaultPassword)
	if err != nil {
		return Account{}
	}
	return Account{User: DefaultUser, Hash: h, Default: true, Panel: DefaultPanel, SSH: DefaultSSH}
})

var (
	ErrUser     = errors.New("manage: bad user name")
	ErrPassword = errors.New("manage: password too short")
	ErrAllow    = errors.New("manage: bad network")
	ErrPort     = errors.New("manage: bad port")
)

// MinPassword is how long a password has to be: it is what stands between the
// office network and a root shell.
const MinPassword = 6

var userRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// WithPassword is the account with another name and password, as typed.
func (a Account) WithPassword(user, password string) (Account, error) {
	user = strings.TrimSpace(user)
	if !userRE.MatchString(user) {
		return a, ErrUser
	}
	if utf8.RuneCountInString(password) < MinPassword || strings.ContainsAny(password, "\r\n\x00") {
		return a, ErrPassword
	}
	h, err := hashPassword(password)
	if err != nil {
		return a, err
	}
	a.User, a.Hash = user, h
	a.Default = user == DefaultUser && password == DefaultPassword
	return a, nil
}

// WithPorts is the account with other ports.
func (a Account) WithPorts(panel, ssh int) (Account, error) {
	if !validPorts(panel, ssh) {
		return a, ErrPort
	}
	a.Panel, a.SSH = panel, ssh
	return a, nil
}

func validPorts(panel, ssh int) bool {
	ok := func(p int) bool { return p >= 1 && p <= 65535 && p != sshInnerPort && p != usbipPort }
	return ok(panel) && ok(ssh) && panel != ssh
}

// Set reports whether a is a whole account.
func (a Account) Set() bool { return a.User != "" && a.Hash != "" }

// Check reports whether user and password are the account's.
func (a Account) Check(user, password string) bool {
	// The password is hashed for a wrong name too, so that the time taken
	// does not say which was wrong.
	ok := checkPassword(password, a.Hash)
	return ok && a.Set() && user == a.User
}

// ParseAllow reads networks separated by spaces, commas or lines. Whole
// continents are not let in by a slip of the hand: /8 is the widest.
func ParseAllow(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(" ,;\r\n\t", r) }) {
		if !strings.Contains(f, "/") {
			f += "/32"
		}
		p, err := netip.ParsePrefix(f)
		if err != nil || !p.Addr().Is4() || p.Bits() < 8 {
			return nil, ErrAllow
		}
		out = append(out, p.Masked())
	}
	if len(out) > 32 {
		return nil, ErrAllow
	}
	return out, nil
}

// AllowText is Allow the way ParseAllow reads it.
func (a Account) AllowText() string {
	var s []string
	for _, p := range a.Allow {
		s = append(s, p.String())
	}
	return strings.Join(s, " ")
}

func parseAccount(b []byte) Account {
	var a Account
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, _ := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		switch k {
		case "user":
			if userRE.MatchString(v) {
				a.User = v
			}
		case "hash":
			if strings.HasPrefix(v, "$6$") && !strings.Contains(v, ":") {
				a.Hash = v
			}
		case "allow":
			a.Allow, _ = ParseAllow(v)
		case "default":
			a.Default = v == "yes"
		case "panelport":
			a.Panel, _ = strconv.Atoi(v)
		case "sshport":
			a.SSH, _ = strconv.Atoi(v)
		}
	}
	if !validPorts(a.Panel, a.SSH) {
		a.Panel, a.SSH = DefaultPanel, DefaultSSH
	}
	return a
}

// Load returns the account in effect, the default one until another is saved.
func Load() Account {
	b, err := os.ReadFile(RunPath)
	if err != nil {
		return defaultAccount()
	}
	if a := parseAccount(b); a.Set() {
		return a
	}
	return defaultAccount()
}

// Save puts a in effect and keeps it for the next boot where it can. persisted is false on a kiosk booted
// from a CD, where it lasts until the next restart.
func Save(a Account, installed bool) (persisted bool, err error) {
	if err := putAccount(RunPath, a); err != nil {
		return false, err
	}
	err = keep(installed, func(path string) error { return putAccount(path, a) }, dataPath, efiName)
	if installed {
		return err == nil, err
	}
	return err == nil, nil
}

// keep runs put on the file's place on the medium the kiosk runs from.
func keep(installed bool, put func(path string) error, data, efi string) error {
	if installed {
		return put(data)
	}
	dev, err := bootenv.LiveDevice()
	if err != nil {
		return err
	}
	return bootenv.WithMounted(dev, "vfat", func(dir string) error {
		return put(filepath.Join(dir, efi))
	})
}

func putAccount(path string, a Account) error {
	if !a.Set() {
		return ErrUser
	}
	def := "no"
	if a.Default {
		def = "yes"
	}
	return writeFile(path, fmt.Appendf(nil, "user=%s\nhash=%s\nallow=%s\ndefault=%s\npanelport=%d\nsshport=%d\n",
		a.User, a.Hash, a.AllowText(), def, a.Panel, a.SSH))
}

// writeFile replaces path whole, readable by root alone.
func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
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
