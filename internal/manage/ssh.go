package manage

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The SSH server is dropbear, listening on the loopback only. What the
// network reaches is a listener here, which hangs up on whoever the guard
// does not admit; dropbear says who got the password wrong.
var (
	sshBin      = "/usr/sbin/dropbear"
	sshKeyBin   = "/usr/bin/dropbearkey"
	sshKeyRun   = "/run/sc-ssh-key"
	sshKeyData  = "/data/simpleclient/ssh-key"
	sshKeyEFI   = "simpleclient/ssh-key"
	sshInner    = "127.0.0.1:" + strconv.Itoa(sshInnerPort)
	etc         = "/etc"
	sshMaxConns = 8
)

// Ports the kiosk itself uses: dropbear's, and the USB devices' (internal/usb).
const (
	sshInnerPort = 2222
	usbipPort    = 3240
)

const maxSSH = 8 * time.Hour

type sshServer struct {
	g         *guard
	installed bool

	mu    sync.Mutex
	user  string
	port  int
	until time.Time
	print string
	l     net.Listener
	cmd   *exec.Cmd
	timer *time.Timer
	conns map[net.Conn]bool
	ports map[string]netip.Addr // our port at dropbear's end: whose it is
}

func newSSH(g *guard, installed bool) *sshServer {
	return &sshServer{g: g, installed: installed}
}

func (s *sshServer) state() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.l == nil {
		return map[string]any{"open": false}
	}
	return map[string]any{"open": true, "until": s.until.Unix(), "user": s.user,
		"port": s.port, "fingerprint": s.print, "connections": len(s.conns)}
}

func (s *sshServer) open(a Account, d time.Duration) error {
	if !a.Set() {
		return errors.New("no account")
	}
	if d < time.Minute || d > maxSSH {
		return errors.New("1 to 480 minutes")
	}
	s.close()
	killStale()
	print, err := s.hostKey()
	if err != nil {
		return fmt.Errorf("host key: %w", err)
	}
	if err := writeUser(a.User, a.Hash); err != nil {
		return err
	}
	l, err := net.Listen("tcp4", ":"+strconv.Itoa(a.SSH))
	if err != nil {
		return err
	}
	cmd := exec.Command(sshBin, "-F", "-E", "-m", "-j", "-k", "-T", "3", "-K", "30",
		"-p", sshInner, "-r", sshKeyRun, "-P", sshPid)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StderrPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		l.Close()
		return err
	}
	s.mu.Lock()
	s.user, s.port, s.until, s.print, s.l, s.cmd = a.User, a.SSH, time.Now().Add(d), print, l, cmd
	s.conns, s.ports = map[net.Conn]bool{}, map[string]netip.Addr{}
	s.timer = time.AfterFunc(d, func() {
		log.Printf("ssh: its time is up")
		s.closeIf(cmd)
	})
	s.mu.Unlock()
	go s.watch(out, cmd)
	go s.accept(l)
	log.Printf("ssh: open to %s for %s", a.User, d)
	return nil
}

func (s *sshServer) close() { s.closeIf(nil) }

// use puts another account in effect while SSH is open: its password and its
// port, for the logins to come. Those that are in stay in, and may be what
// changed it.
func (s *sshServer) use(a Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.l == nil {
		return nil
	}
	if a.SSH != s.port {
		l, err := net.Listen("tcp4", ":"+strconv.Itoa(a.SSH))
		if err != nil {
			return err
		}
		s.l.Close()
		s.l, s.port = l, a.SSH
		go s.accept(l)
	}
	s.user = a.User
	return writeUser(a.User, a.Hash)
}

// closeIf shuts the server that runs as cmd, or whichever there is.
func (s *sshServer) closeIf(cmd *exec.Cmd) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.l == nil || (cmd != nil && s.cmd != cmd) {
		return
	}
	s.timer.Stop()
	s.l.Close()
	for c := range s.conns {
		c.Close()
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
	gone := s.cmd
	go func() { _ = gone.Wait() }()
	s.l, s.cmd = nil, nil
	_ = writeUser("", "")
	log.Printf("ssh: closed")
}

func (s *sshServer) accept(l net.Listener) {
	gl := guarded{l, s.g}
	for {
		c, err := gl.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		full := s.l != l || len(s.conns) >= sshMaxConns
		if !full {
			s.conns[c] = true
		}
		s.mu.Unlock()
		if full {
			c.Close()
			continue
		}
		go s.relay(c)
	}
}

func (s *sshServer) relay(c net.Conn) {
	from := remoteAddr(c.RemoteAddr())
	defer func() {
		c.Close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
	}()
	// dropbear takes a moment to listen after it is started.
	var in net.Conn
	var err error
	for range 20 {
		if in, err = net.DialTimeout("tcp4", sshInner, time.Second); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return
	}
	defer in.Close()
	_, port, _ := net.SplitHostPort(in.LocalAddr().String())
	s.mu.Lock()
	s.ports[port] = from
	s.mu.Unlock()
	defer func() {
		// Its last words about this connection may still be on their way.
		time.AfterFunc(5*time.Second, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.ports[port] == from {
				delete(s.ports, port)
			}
		})
	}()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(in, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, in); done <- struct{}{} }()
	<-done
}

// What dropbear logs of a login that failed, and of one that did not.
var (
	sshWrong = regexp.MustCompile(`(?i)(?:bad password attempt|login attempt for nonexistent user).* from 127\.0\.0\.1:(\d+)`)
	sshRight = regexp.MustCompile(`(?i)password auth succeeded for .* from 127\.0\.0\.1:(\d+)`)
)

func (s *sshServer) watch(r io.Reader, cmd *exec.Cmd) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		wrong, right := sshWrong.FindStringSubmatch(line), sshRight.FindStringSubmatch(line)
		if wrong == nil && right == nil {
			continue
		}
		port := append(wrong, right...)[1]
		s.mu.Lock()
		from, ok := s.ports[port]
		s.mu.Unlock()
		if !ok {
			continue
		}
		if right != nil {
			s.g.passed(from)
			log.Printf("ssh: login from %s", from)
			continue
		}
		log.Printf("ssh: wrong password from %s", from)
		if s.g.failed(from) {
			log.Printf("ssh: %s shut out: too many wrong passwords", from)
			s.mu.Lock()
			for c := range s.conns {
				if remoteAddr(c.RemoteAddr()) == from {
					c.Close()
				}
			}
			s.mu.Unlock()
		}
	}
	// dropbear has gone: so does the port.
	s.closeIf(cmd)
}

// sshPid is where dropbear says which process it is.
var sshPid = "/run/sc-ssh.pid"

// killStale ends a dropbear left over from a kiosk program that ended without
// closing it: it has the port the next one needs.
func killStale() {
	b, err := os.ReadFile(sshPid)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return
	}
	if name, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm"); strings.TrimSpace(string(name)) != "dropbear" {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for range 20 {
		if c, err := net.DialTimeout("tcp4", sshInner, time.Second); err != nil {
			return
		} else {
			c.Close()
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// hostKey makes the server's key the first time, and says its fingerprint.
func (s *sshServer) hostKey() (string, error) {
	if _, err := os.Stat(sshKeyRun); err != nil {
		if out, err := exec.Command(sshKeyBin, "-t", "ed25519", "-f", sshKeyRun).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		if b, err := os.ReadFile(sshKeyRun); err == nil {
			_ = keep(s.installed, func(p string) error { return writeFile(p, b) }, sshKeyData, sshKeyEFI)
		}
	}
	out, err := exec.Command(sshKeyBin, "-y", "-f", sshKeyRun).Output()
	if err != nil {
		return "", err
	}
	for _, f := range strings.Fields(string(out)) {
		if strings.HasPrefix(f, "SHA256:") {
			return f, nil
		}
	}
	return "", nil
}

// writeUser gives the system the one account that may log in, root or root
// under another name; "" takes it away.
func writeUser(user, hash string) error {
	passwd, shadow := "root:x:0:0:root:/tmp:/bin/sh\n", "root:!:0:0:99999:7:::\n"
	if user != "" {
		if !userRE.MatchString(user) || !strings.HasPrefix(hash, "$6$") || strings.ContainsAny(hash, ":\n") {
			return ErrUser
		}
		if user == "root" {
			shadow = ""
		} else {
			passwd += user + ":x:0:0:" + user + ":/tmp:/bin/sh\n"
		}
		shadow += user + ":" + hash + ":" + strconv.Itoa(int(time.Now().Unix()/86400)) + ":0:99999:7:::\n"
	}
	if err := writeFile(filepath.Join(etc, "shadow"), []byte(shadow)); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(etc, "passwd"), []byte(passwd)); err != nil {
		return err
	}
	return os.Chmod(filepath.Join(etc, "passwd"), 0o644)
}
