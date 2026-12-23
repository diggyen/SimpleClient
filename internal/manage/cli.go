package manage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/diggyen/SimpleClient/internal/bootenv"
)

// pidPath says which process is the kiosk, for sc-panel to tell.
var pidPath = "/run/sc-kiosk.pid"

// Hangups is sent to whenever sc-panel has changed the account.
func Hangups() <-chan os.Signal {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGHUP)
	_ = os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o600)
	return c
}

// PortFree reports whether a port can be listened on.
func PortFree(port int) bool {
	l, err := net.Listen("tcp4", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

const usage = `sc-panel                       show the panel's account and ports
sc-panel password              set a new password
sc-panel user NAME             set the user name
sc-panel ports PANEL SSH       set the ports
sc-panel allow [NETWORK...]    set the networks let in besides the kiosk's own

sc-panel status                what the kiosk is doing, all of it, as JSON
sc-panel log                   the last lines it logged
sc-panel reboot                restart the machine
sc-panel poweroff              switch it off; it cannot be switched on from here
sc-panel restart-kiosk         restart the kiosk's own program; SSH closes with it
sc-panel disconnect            end the remote desktop session
sc-panel sound                 list the outputs
sc-panel sound test [OUTPUT]   play the test sound
sc-panel sound set [OUTPUT]    use an output from now on, in a session too; none: automatic
sc-panel display [WxH]         restart at a resolution; none: the display's own
sc-panel display-keep          keep the resolution being tried
sc-panel detect                look again for displays, sound and other devices, and list them
sc-panel drivers               list the devices: driver, whether it works, and why not
sc-panel drivers -v            the same, with the kernel's last lines on each
sc-panel drivers restart DEV   restart one's driver, DEV as listed: "pci 0000:00:1f.3"
sc-panel driver                load the graphics card's driver when in safe graphics, which
                               ends the session; otherwise restart to detect the card afresh
sc-panel update                check for a new release
sc-panel update install        install it, and restart
sc-panel update file FILE      install simpleclient-update.tar, - for standard input
                               (--idle after either: restart once no one is in a session)
`

// CLI is sc-panel, the panel's account from a shell on the kiosk.
func CLI(args []string) int {
	if len(args) > 0 {
		if done, err := control(args, os.Stdout); done {
			if err != nil {
				fmt.Fprintln(os.Stderr, "sc-panel:", err)
				return 1
			}
			return 0
		}
	}
	installed := bootenv.Current().Installed()
	err := cli(args, os.Stdin, os.Stdout, func(a Account) error {
		persisted, err := Save(a, installed)
		if err != nil {
			return err
		}
		if !persisted {
			fmt.Println("Nowhere to keep it: this lasts until the next restart.")
		}
		b, err := os.ReadFile(pidPath)
		if err != nil {
			return err
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 1 {
			return errors.New("the kiosk is not running")
		}
		return syscall.Kill(pid, syscall.SIGHUP)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "sc-panel:", strings.TrimPrefix(err.Error(), "manage: "))
		return 1
	}
	return 0
}

// control is the commands the running kiosk carries out; done is false for
// the ones about the account.
func control(args []string, out io.Writer) (done bool, err error) {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	name, in := "", map[string]any{}
	switch args[0] {
	case "status", "sound":
		name = "state"
		if arg(1) == "test" || arg(1) == "set" {
			name, in["key"] = "sound."+args[1], arg(2)
		}
	case "log":
		name = "log.get"
	case "reboot":
		name = "restart"
	case "poweroff":
		name = "poweroff"
	case "restart-kiosk":
		name = "kiosk.restart"
	case "disconnect":
		name = "session.disconnect"
	case "display":
		name, in["mode"] = "display.set", arg(1)
	case "display-keep":
		name = "display.keep"
	case "drivers":
		name = "drivers.list"
		if arg(1) == "restart" {
			name, in["key"] = "drivers.restart", strings.Join(args[2:], " ")
		}
	case "detect":
		name = "hardware.detect"
	case "driver":
		name = "graphics.retry"
	case "update":
		name = "update.check"
		if arg(1) == "install" {
			name, in["idle"] = "update.apply", args[len(args)-1] == "--idle"
		}
		if arg(1) == "file" {
			f := os.Stdin
			if arg(2) != "-" {
				var err error
				if f, err = os.Open(arg(2)); err != nil {
					return true, err
				}
				defer f.Close()
			}
			in["idle"] = args[len(args)-1] == "--idle"
			data, err := askWith("update.file", in, f)
			if err == nil {
				fmt.Fprintf(out, "Installed %s; the kiosk restarts into it.\n", data)
			}
			return true, err
		}
	default:
		return false, nil
	}
	data, err := ask(name, in)
	if err != nil {
		return true, err
	}
	var st struct {
		Sound struct {
			Saved, Active string
			Outputs       []struct{ Key, Kind, Name string }
			Jacks         []struct {
				Name    string
				Plugged bool
			}
		}
		Update struct {
			Current, Latest string
			Available       bool
		}
		Lines   []string
		Devices []struct {
			ID, Kind, Name, Driver, Status string
			Log                            []string
		}
	}
	_ = json.Unmarshal(data, &st)
	switch {
	case args[0] == "status":
		var b bytes.Buffer
		_ = json.Indent(&b, data, "", "  ")
		fmt.Fprintln(out, b.String())
	case args[0] == "sound" && name == "state":
		for _, o := range st.Sound.Outputs {
			note := ""
			if o.Key == st.Sound.Saved {
				note += "  saved"
			}
			if o.Key == st.Sound.Active {
				note += "  in use"
			}
			fmt.Fprintf(out, "%-14s %s, %s%s\n", o.Key, o.Kind, o.Name, note)
		}
		for _, j := range st.Sound.Jacks {
			fmt.Fprintf(out, "%s: %s\n", j.Name, map[bool]string{true: "plugged in", false: "empty"}[j.Plugged])
		}
	case args[0] == "drivers":
		why := map[string]string{"works": "works", "none": "needs no driver", "missing": "NO DRIVER in this kernel",
			"nottaken": "DRIVER FAILED: there is one, and it did not take the device",
			"safe":     "LEFT OFF: safe graphics; sc-panel driver tries it again"}
		for _, d := range st.Devices {
			fmt.Fprintf(out, "%s  %s  %s\n    %s", d.ID, d.Kind, d.Name, why[d.Status])
			if d.Driver != "" {
				fmt.Fprintf(out, ", driver %s", d.Driver)
			}
			fmt.Fprintln(out)
			if d.Status == "works" && arg(1) != "-v" || d.Status == "none" {
				continue
			}
			for _, l := range d.Log {
				fmt.Fprintln(out, "    |", l)
			}
		}
	case args[0] == "log" || args[0] == "detect":
		for _, l := range st.Lines {
			fmt.Fprintln(out, l)
		}
	case name == "update.check":
		if data, err = ask("state", nil); err == nil {
			_ = json.Unmarshal(data, &st)
			fmt.Fprintf(out, "here %s, latest %s\n", st.Update.Current, st.Update.Latest)
		}
		return true, err
	default:
		fmt.Fprintln(out, "Done.")
	}
	return true, nil
}

func cli(args []string, in io.Reader, out io.Writer, save func(Account) error) error {
	a := Load()
	var err error
	switch {
	case len(args) == 0:
		fmt.Fprintf(out, "user      %s\npanel     https, port %d\nssh       port %d\nnetworks  the kiosk's own %s\n",
			a.User, a.Panel, a.SSH, a.AllowText())
		if a.Default {
			fmt.Fprintln(out, "The password is the one every kiosk comes with.")
		}
		return nil
	case args[0] == "password" && len(args) == 1:
		r := bufio.NewReader(in)
		ask := func(what string) (string, error) {
			fmt.Fprint(out, what)
			echo(false)
			defer func() { echo(true); fmt.Fprintln(out) }()
			s, err := r.ReadString('\n')
			return strings.TrimRight(s, "\r\n"), err
		}
		p1, err1 := ask("New password: ")
		p2, err2 := ask("Once more: ")
		if err := errors.Join(err1, err2); err != nil {
			return err
		}
		if p1 != p2 {
			return errors.New("the two differ; nothing changed")
		}
		a, err = a.WithPassword(a.User, p1)
	case args[0] == "user" && len(args) == 2:
		if !userRE.MatchString(args[1]) {
			return ErrUser
		}
		a.Default = a.Default && args[1] == a.User
		a.User = args[1]
	case args[0] == "ports" && len(args) == 3:
		panel, _ := strconv.Atoi(args[1])
		ssh, _ := strconv.Atoi(args[2])
		a, err = a.WithPorts(panel, ssh)
	case args[0] == "allow":
		a.Allow, err = ParseAllow(strings.Join(args[1:], " "))
	default:
		fmt.Fprint(out, usage)
		return errors.New("not understood")
	}
	if err != nil {
		return err
	}
	if err := save(a); err != nil {
		return err
	}
	fmt.Fprintln(out, "Changed.")
	return nil
}

// echo turns the terminal's echo on or off, where there is one.
func echo(on bool) {
	arg := "-echo"
	if on {
		arg = "echo"
	}
	c := exec.Command("stty", arg)
	c.Stdin = os.Stdin
	_ = c.Run()
}
