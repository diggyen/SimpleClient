package ui

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/diggyen/SimpleClient/internal/audio"
	"github.com/diggyen/SimpleClient/internal/bootenv"
	"github.com/diggyen/SimpleClient/internal/clock"
	"github.com/diggyen/SimpleClient/internal/display"
	"github.com/diggyen/SimpleClient/internal/i18n"
	"github.com/diggyen/SimpleClient/internal/manage"
	"github.com/diggyen/SimpleClient/internal/netconf"
	"github.com/diggyen/SimpleClient/internal/rdp"
	"github.com/diggyen/SimpleClient/internal/version"
)

// netTrial is how long the panel has to be opened again after its network
// settings were changed, before the ones before come back: the new address,
// the browser's question about the certificate and the password take a while.
var netTrial = 3 * time.Minute

// exitKiosk ends the program, for /init to start it again; tests replace it.
var exitKiosk = func() { os.Exit(0) }

// The network settings' way to the system; tests replace them.
var (
	netLoad  = netconf.Load
	netTry   = netconf.Try
	netSave  = netconf.Save
	netApply = netconf.Apply
)

// remote is the kiosk as the management panel sees it (manage.Kiosk).
type remote struct {
	state  *UIState
	screen image.Rectangle
	log    *manage.Log
	srv    *manage.Server
	began  time.Time

	mu   sync.Mutex
	view *view
	// trial is the network settings before the ones being tried, until the
	// panel is opened under them.
	trial *netTrialState
	// outs caches the displays: asking takes the kernel a while.
	outs   []display.Output
	outsAt time.Time
}

type netTrialState struct {
	before, now netconf.Config
	timer       *time.Timer
	applied     bool
}

// startRemote starts the panel, with whatever account is in effect.
func startRemote(state *UIState, screen image.Rectangle, l *manage.Log) *remote {
	r := &remote{state: state, screen: screen, log: l, began: time.Now()}
	r.srv = manage.New(r, state.Boot.Installed())
	go func() {
		go r.srv.ServeControl()
		// sc-panel, over SSH, changes the account's file and says so with a
		// hangup signal.
		hup := manage.Hangups()
		for {
			if err := r.srv.Use(manage.Load()); err != nil {
				log.Printf("panel: %v", err)
			}
			<-hup
			log.Printf("panel: its account was changed over SSH")
		}
	}()
	return r
}

// kioskAddr is the address the kiosk has, without its prefix length, and
// whether it was set here.
func kioskAddr() (string, bool) {
	a, _, _ := strings.Cut(netconf.Current(pickInterface()).Address, "/")
	return a, netconf.Load().Static
}

func (r *remote) Hello() map[string]any {
	st := netconf.Current(pickInterface())
	dmi := func(n string) string {
		b, _ := os.ReadFile("/sys/class/dmi/id/" + n)
		return strings.TrimSpace(string(b))
	}
	acc := r.srv.Account()
	r.state.Mu.Lock()
	defer r.state.Mu.Unlock()
	return map[string]any{
		"version": version.Version, "installed": r.state.Boot.Installed(), "slot": r.state.Boot.Slot,
		"kernel": line("/proc/sys/kernel/osrelease"), "model": strings.TrimSpace(dmi("sys_vendor") + " " + dmi("product_name")),
		"mac": line("/sys/class/net/" + st.Interface + "/address"), "gpu": bootenv.GPUs(),
		"safeGraphics": r.state.SafeGfx, "driverOff": r.state.DriverOff,
		"started": r.began.Unix(), "defaultAccount": acc.Default,
		"user": acc.User, "allow": acc.AllowText(), "panelPort": acc.Panel, "sshPort": acc.SSH,
		"minPassword": manage.MinPassword,
	}
}

func (r *remote) outputs() []display.Output {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.outsAt) > 10*time.Second {
		r.outs, r.outsAt = probeOutputs(), time.Now()
	}
	return r.outs
}

func (r *remote) State() map[string]any {
	outs := r.outputs()
	choices := []string{""}
	for _, m := range display.Choices(outs) {
		choices = append(choices, m.String())
	}
	var sounds, jacks []map[string]any
	for _, d := range soundOutputs() {
		sounds = append(sounds, map[string]any{"key": d.Key(), "kind": d.Kind.String(), "name": d.Name, "monitor": d.Monitor})
	}
	for _, j := range soundJacks() {
		jacks = append(jacks, map[string]any{"name": j.Name, "plugged": j.Plugged})
	}
	timeKnown, behind := clock.Status()
	active := ""
	if d, ok := (&audio.Selector{}).Output(); ok {
		active = d.Key()
	}
	iface := pickInterface()
	st, lease, conf := netconf.Current(iface), netconf.Lease(iface), netLoad()
	mode := "dhcp"
	if conf.Static {
		mode = "static"
	}

	r.mu.Lock()
	var viewer map[string]any
	if r.view != nil {
		viewer = map[string]any{"by": r.view.v.By, "control": r.view.control}
	}
	trial := r.trial != nil
	r.mu.Unlock()

	s := r.state
	s.Mu.Lock()
	defer s.Mu.Unlock()
	var session map[string]any
	if s.active != nil {
		session = map[string]any{"server": s.active.Host.DisplayName(), "address": s.active.Host.AddrRDP(),
			"user": s.active.User, "since": s.active.Since.Unix()}
	}
	screen := "dialog"
	switch s.Screen {
	case ScreenDiscovery, ScreenAuto:
		screen = "list"
	case ScreenConnecting:
		screen = "connecting"
	case ScreenSession:
		screen = "session"
	}
	u := &s.Update
	return map[string]any{
		"clock":  map[string]any{"known": timeKnown, "wasBehind": int(behind.Seconds())},
		"screen": screen, "session": session, "viewer": viewer, "ssh": r.srv.SSH(),
		"display": map[string]any{"now": display.Mode{W: r.screen.Dx(), H: r.screen.Dy()}.String(),
			"saved": s.Boot.Video, "blind": display.Blind(outs), "choices": choices,
			"trial": s.Screen == ScreenDisplay && s.Display.Confirm},
		"sound": map[string]any{"saved": soundChoice(), "active": active, "outputs": sounds, "jacks": jacks},
		"network": map[string]any{"mode": mode, "iface": st.Interface, "address": st.Address,
			"gateway": lease.Gateway, "dns": lease.DNS, "carrier": st.Carrier, "trial": trial},
		"update": map[string]any{"current": version.Version, "latest": u.Latest.Tag, "available": u.Available(),
			"checked": u.Checked, "busy": u.Phase != UpdateIdle, "done": u.Done >> 20, "total": u.Total >> 20, "error": u.Err},
	}
}

// Arrived is the panel having been opened: under network settings on trial,
// that is what they were waiting for.
func (r *remote) Arrived(*manage.Visitor) {
	r.mu.Lock()
	t := r.trial
	if t == nil || !t.applied {
		r.mu.Unlock()
		return
	}
	t.timer.Stop()
	r.trial = nil
	r.mu.Unlock()
	if _, err := netSave(t.now, r.installed()); err != nil {
		log.Printf("network: cannot be kept: %v", err)
		return
	}
	log.Printf("network: the panel was opened under the new settings; kept")
}

func (r *remote) Left(v *manage.Visitor) {
	r.log.Unfollow(v)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.view != nil && r.view.v == v {
		r.view.end()
	}
}

func (r *remote) Input(v *manage.Visitor, raw json.RawMessage) {
	r.mu.Lock()
	w := r.view
	r.mu.Unlock()
	if w != nil && w.v == v {
		w.input(r.state, raw)
	}
}

func (r *remote) inSession() bool {
	r.state.Mu.Lock()
	defer r.state.Mu.Unlock()
	return r.state.active != nil
}

func (r *remote) installed() bool {
	r.state.Mu.Lock()
	defer r.state.Mu.Unlock()
	return r.state.Boot.Installed()
}

// msg is an error of the panel's, in the kiosk's language.
func msg(k i18n.Key) error { return errors.New(i18n.T(k)) }

func (r *remote) Command(ctx context.Context, v *manage.Visitor, name string, raw json.RawMessage) (any, func(), error) {
	var a struct {
		Key, Mode                             string
		Address, Mask, Gateway                string
		DNS                                   []string
		Minutes, MaxWidth, PanelPort, SSHPort int
		Control, Idle                         bool
		Current, User, Password, Allow        string
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, nil, msg(i18n.RemoteBad)
		}
	}
	s := r.state
	switch name {
	case "restart":
		return nil, func() { time.AfterFunc(powerDelay, restart) }, nil
	case "kiosk.restart":
		// /init starts the program again; SSH, which it runs, goes with it.
		return nil, func() {
			time.AfterFunc(powerDelay, func() {
				r.srv.CloseSSH()
				exitKiosk()
			})
		}, nil
	case "poweroff":
		return nil, func() { time.AfterFunc(powerDelay, powerOff) }, nil
	case "graphics.retry":
		s.Mu.Lock()
		off, safe, boot, cur := s.DriverOff, s.SafeGfx, s.Boot, s.active
		s.Mu.Unlock()
		if safe {
			// Nothing has the card yet: its driver can be loaded here and now,
			// as /init would. Only the kiosk's program starts over.
			return nil, func() {
				if cur != nil {
					disconnect(s, cur)
				}
				go loadGraphics(boot)
			}, nil
		}
		// Left on the firmware framebuffer, the next boot has to be told to
		// try; otherwise every boot looks for the card and its driver.
		if off {
			if err := retryGraphics(boot); err != nil {
				return nil, nil, err
			}
		}
		return nil, func() { time.AfterFunc(powerDelay, restart) }, nil
	case "drivers.list", "drivers.restart":
		s.Mu.Lock()
		safe, session := s.SafeGfx, s.active != nil
		s.Mu.Unlock()
		if name == "drivers.list" {
			return map[string]any{"devices": devices(safe)}, nil, nil
		}
		all, err := restartDriver(a.Key, safe, session)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"devices": all}, nil, nil
	case "hardware.detect":
		found := detectHardware()
		r.mu.Lock()
		r.outsAt = time.Time{}
		r.mu.Unlock()
		return map[string]any{"lines": found}, nil, nil
	case "session.disconnect":
		s.Mu.Lock()
		cur := s.active
		s.Mu.Unlock()
		if cur == nil {
			return nil, nil, msg(i18n.RemoteNoSession)
		}
		disconnect(s, cur)
		return nil, nil, nil

	case "sound.test":
		d, ok := soundAuto()
		if a.Key != "" {
			d, ok = findOutput(a.Key)
		}
		if !ok {
			return nil, nil, msg(i18n.SoundNone)
		}
		return nil, nil, rdp.WithSoundCard(r.inSession(), func() error { return soundTest(d) })
	case "sound.set":
		if _, ok := findOutput(a.Key); a.Key != "" && !ok {
			return nil, nil, msg(i18n.SoundNone)
		}
		installed := r.installed()
		return nil, nil, rdp.WithSoundCard(r.inSession(), func() error {
			_, err := soundSave(a.Key, installed)
			return err
		})

	case "display.set":
		return r.setDisplay(a.Mode)
	case "display.keep":
		s.Mu.Lock()
		defer s.Mu.Unlock()
		if s.Screen != ScreenDisplay || !s.Display.Confirm || s.Display.Going {
			return nil, nil, msg(i18n.RemoteNoTrial)
		}
		displayKeep(s)
		return nil, nil, nil

	case "network.set":
		c, err := netconf.FromForm(a.Mode == "static", pickInterface(), a.Address, a.Mask, a.Gateway, a.DNS...)
		if err != nil {
			return nil, nil, errors.New(netFormError(err))
		}
		return r.setNetwork(c)

	case "update.check":
		if !r.installed() {
			return nil, nil, msg(i18n.RemoteLive)
		}
		if err := checkUpdate(s); err != nil {
			return nil, nil, errors.New(updateReason(err))
		}
		return nil, nil, nil
	case "update.apply":
		s.Mu.Lock()
		defer s.Mu.Unlock()
		switch {
		case !s.Boot.Installed():
			return nil, nil, msg(i18n.RemoteLive)
		case s.Update.Phase != UpdateIdle || !s.Update.Available():
			return nil, nil, msg(i18n.RemoteNoUpdate)
		}
		if s.Screen == ScreenDiscovery {
			s.Transition(ScreenUpdate)
		}
		s.Update.WhenIdle = a.Idle
		startUpdate(s)
		return nil, nil, nil

	case "log.get":
		return map[string]any{"lines": r.log.Lines()}, nil, nil
	case "log.start":
		r.log.Follow(v)
		return nil, nil, nil
	case "log.stop":
		r.log.Unfollow(v)
		return nil, nil, nil

	case "ssh.open":
		return nil, nil, r.srv.OpenSSH(time.Duration(a.Minutes) * time.Minute)
	case "ssh.close":
		r.srv.CloseSSH()
		return nil, nil, nil

	case "screen.start":
		if !v.Page() {
			return nil, nil, msg(i18n.RemoteBad)
		}
		w := &view{v: v, control: a.Control, width: viewWidth, stop: make(chan struct{})}
		if a.MaxWidth >= 320 && a.MaxWidth <= 3840 {
			w.width = a.MaxWidth
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.view != nil {
			return nil, nil, errors.New(i18n.Tf(i18n.RemoteViewed, r.view.v.By))
		}
		r.view = w
		go func() {
			w.run(s)
			r.mu.Lock()
			r.view = nil
			r.mu.Unlock()
		}()
		return nil, nil, nil
	case "screen.stop":
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.view != nil && r.view.v == v {
			r.view.end()
		}
		return nil, nil, nil

	case "account.set":
		cur := r.srv.Account()
		if !v.Page() || !r.srv.CheckAgain(v, a.Current) {
			return nil, nil, msg(i18n.PanelErrCurrent)
		}
		acc, err := cur.WithPassword(a.User, a.Password)
		if err != nil {
			return nil, nil, errors.New(panelReason(err))
		}
		return r.setAccount(acc)
	case "ports.set":
		cur := r.srv.Account()
		if !v.Page() || !r.srv.CheckAgain(v, a.Current) {
			return nil, nil, msg(i18n.PanelErrCurrent)
		}
		acc, err := cur.WithPorts(a.PanelPort, a.SSHPort)
		if err != nil {
			return nil, nil, errors.New(panelReason(err))
		}
		for _, p := range []int{acc.Panel, acc.SSH} {
			if p != cur.Panel && p != cur.SSH && !manage.PortFree(p) {
				return nil, nil, msg(i18n.PanelErrPort)
			}
		}
		return r.setAccount(acc)
	case "allow.set":
		allow, err := manage.ParseAllow(a.Allow)
		if err != nil {
			return nil, nil, errors.New(panelReason(err))
		}
		if !manage.Admits(allow, v.From) {
			return nil, nil, errors.New(i18n.Tf(i18n.RemoteShutOut, v.From.String()))
		}
		_, err = manage.Save(r.srv.SetAllow(allow), r.installed())
		return nil, nil, err
	}
	return nil, nil, msg(i18n.RemoteBad)
}

// setAccount keeps acc and puts it in effect once the answer has left:
// everyone logs in again, the page that asked too.
func (r *remote) setAccount(acc manage.Account) (any, func(), error) {
	if _, err := manage.Save(acc, r.installed()); err != nil {
		return nil, nil, err
	}
	return nil, func() {
		time.AfterFunc(time.Second/2, func() {
			if err := r.srv.Use(acc); err != nil {
				log.Printf("panel: %v", err)
			}
		})
	}, nil
}

// Update installs an update sent to the kiosk (manage.Kiosk).
func (r *remote) Update(ctx context.Context, body io.Reader, size int64, sum string, whenIdle bool) (string, error) {
	return installSent(ctx, r.state, body, size, sum, whenIdle)
}

func findOutput(key string) (audio.Device, bool) {
	for _, d := range soundOutputs() {
		if d.Key() == key {
			return d, true
		}
	}
	return audio.Device{}, false
}

// remoteTrial marks a resolution as set from the panel: the boot that tries
// it then waits longer for an answer, which has to come from there.
var remoteTrial = "/data/simpleclient/display-remote"

func (r *remote) setDisplay(mode string) (any, func(), error) {
	s := r.state
	s.Mu.Lock()
	boot, driver := s.Boot, s.DriverOff
	s.Mu.Unlock()
	if !boot.Installed() {
		return nil, nil, msg(i18n.RemoteLive)
	}
	if _, ok := display.Parse(mode); mode != "" && !ok {
		return nil, nil, msg(i18n.RemoteBad)
	}
	if err := tryVideo(boot, mode); err != nil {
		return nil, nil, err
	}
	if driver {
		if err := retryGraphics(boot); err != nil {
			return nil, nil, err
		}
	}
	if err := os.WriteFile(remoteTrial, nil, 0o600); err != nil {
		log.Printf("display: %v", err)
	}
	return nil, func() { time.AfterFunc(powerDelay, restart) }, nil
}

// setNetwork puts c in effect without keeping it, and goes back to the
// settings before unless the panel is opened again: an address no one can
// reach leaves no one to correct it.
func (r *remote) setNetwork(c netconf.Config) (any, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.trial != nil {
		return nil, nil, msg(i18n.RemoteTrial)
	}
	before := netLoad()
	c.Port = before.Port
	t := &netTrialState{before: before, now: c}
	t.timer = time.AfterFunc(netTrial, func() { r.revertNetwork(t) })
	r.trial = t
	return nil, func() {
		// The answer gets a moment to leave by the address it came to.
		time.AfterFunc(time.Second, func() {
			r.apply(c)
			r.mu.Lock()
			t.applied = true
			r.mu.Unlock()
			r.srv.HangUp() // pages at the old address; opened again, they count
		})
	}, nil
}

func (r *remote) revertNetwork(t *netTrialState) {
	r.mu.Lock()
	if r.trial != t {
		r.mu.Unlock()
		return
	}
	r.trial = nil
	r.mu.Unlock()
	log.Printf("network: the panel was not opened under the new settings; going back")
	r.apply(t.before)
}

func (r *remote) apply(c netconf.Config) {
	if err := netTry(c); err != nil {
		log.Printf("network: %v", err)
		return
	}
	if err := netApply(); err != nil {
		log.Printf("network: %v", err)
	}
	r.state.Mu.Lock()
	r.state.Subnet = "" // the network ticker scans the new one
	r.state.Mu.Unlock()
}

// panelReason says why an account was not taken.
func panelReason(err error) string {
	switch {
	case errors.Is(err, manage.ErrUser):
		return i18n.T(i18n.PanelErrUser)
	case errors.Is(err, manage.ErrPassword):
		return i18n.Tf(i18n.PanelErrPassword, manage.MinPassword)
	case errors.Is(err, manage.ErrPort):
		return i18n.T(i18n.PanelErrPort)
	case errors.Is(err, manage.ErrAllow):
		return i18n.T(i18n.PanelErrAllow)
	}
	return err.Error()
}
