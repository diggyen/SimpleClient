package manage

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// inTemp has everything the package keeps go to a directory of the test's.
func inTemp(t *testing.T) {
	dir := t.TempDir()
	old := []string{RunPath, dataPath, certRun, certData, sshKeyRun, sshKeyData, etc}
	RunPath, dataPath = filepath.Join(dir, "run"), filepath.Join(dir, "data")
	certRun, certData = filepath.Join(dir, "certrun"), filepath.Join(dir, "certdata")
	sshKeyRun, sshKeyData, etc = filepath.Join(dir, "keyrun"), filepath.Join(dir, "keydata"), filepath.Join(dir, "etc")
	t.Cleanup(func() {
		RunPath, dataPath, certRun, certData, sshKeyRun, sshKeyData, etc = old[0], old[1], old[2], old[3], old[4], old[5], old[6]
	})
}

type fakeKiosk struct {
	inputs chan string
	left   chan bool
}

func (k *fakeKiosk) Hello() map[string]any { return map[string]any{"version": "v9"} }
func (k *fakeKiosk) State() map[string]any { return map[string]any{"screen": "list"} }
func (k *fakeKiosk) Command(_ context.Context, v *Visitor, name string, _ json.RawMessage) (any, func(), error) {
	if name == "frame" {
		return nil, nil, v.Frame(make([]byte, 70000))
	}
	return map[string]string{"by": v.By}, nil, nil
}
func (k *fakeKiosk) Update(_ context.Context, b io.Reader, _ int64, _ string, idle bool) (string, error) {
	p, err := io.ReadAll(b)
	return fmt.Sprintf("v%d-%v", len(p), idle), err
}
func (k *fakeKiosk) Input(_ *Visitor, b json.RawMessage) { k.inputs <- string(b) }
func (k *fakeKiosk) Arrived(*Visitor)                    {}
func (k *fakeKiosk) Left(*Visitor)                       { k.left <- true }

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

type browser struct {
	t      *testing.T
	base   string
	cookie *http.Cookie
}

func (b *browser) post(path, origin, body string) *http.Response {
	b.t.Helper()
	r, _ := http.NewRequest("POST", b.base+path, strings.NewReader(body))
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	c := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}
	resp, err := c.Do(r)
	if err != nil {
		return nil
	}
	resp.Body.Close()
	for _, k := range resp.Cookies() {
		b.cookie = k
	}
	return resp
}

func (b *browser) ws(origin string) (net.Conn, *bufio.Reader, int) {
	b.t.Helper()
	host := strings.TrimPrefix(b.base, "https://")
	c, err := tls.Dial("tcp", host, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		b.t.Fatal(err)
	}
	r, _ := http.NewRequest("GET", b.base+"/ws", nil)
	r.Header.Set("Origin", origin)
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Sec-WebSocket-Version", "13")
	r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	_ = r.Write(c)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, r)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { c.Close() })
	return c, br, resp.StatusCode
}

func sendFrame(c net.Conn, s string) {
	h := []byte{0x80 | opText, 0x80 | 126}
	h = binary.BigEndian.AppendUint16(h, uint16(len(s)))
	var m [4]byte
	_, _ = rand.Read(m[:])
	h = append(h, m[:]...)
	for i := range len(s) {
		h = append(h, s[i]^m[i&3])
	}
	_, _ = c.Write(h)
}

func readFrame(t *testing.T, c net.Conn, r *bufio.Reader) (byte, []byte) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var h [8]byte
	if _, err := io.ReadFull(r, h[:2]); err != nil {
		t.Fatal(err)
	}
	n := uint64(h[1])
	op := h[0] & 15
	if n == 126 {
		_, _ = io.ReadFull(r, h[:2])
		n = uint64(binary.BigEndian.Uint16(h[:2]))
	} else if n == 127 {
		_, _ = io.ReadFull(r, h[:8])
		n = binary.BigEndian.Uint64(h[:8])
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		t.Fatal(err)
	}
	return op, b
}

func readMsg(t *testing.T, c net.Conn, r *bufio.Reader, kind string) map[string]any {
	t.Helper()
	for {
		op, b := readFrame(t, c, r)
		var m map[string]any
		if op == opText && json.Unmarshal(b, &m) == nil && m["type"] == kind {
			return m
		}
	}
}

func startPanel(t *testing.T) (*Server, *fakeKiosk, *browser, Account) {
	inTemp(t)
	k := &fakeKiosk{inputs: make(chan string, 4), left: make(chan bool, 4)}
	s := New(k, true)
	a, err := Load().WithPorts(freePort(t), freePort(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Use(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		_ = s.http.Close()
	})
	return s, k, &browser{t: t, base: "https://127.0.0.1:" + strconv.Itoa(a.Panel)}, a
}

func TestPanel(t *testing.T) {
	s, k, b, a := startPanel(t)
	good := `{"user":"root","password":"` + DefaultPassword + `"}`

	if _, _, code := b.ws(b.base); code != 401 {
		t.Errorf("without a session the socket answers %d", code)
	}
	if r := b.post("/login", "https://evil.example", good); r.StatusCode != 403 {
		t.Errorf("login from another site: %d", r.StatusCode)
	}
	if r := b.post("/login", b.base, `{"user":"root","password":"nope"}`); r.StatusCode != 401 {
		t.Errorf("wrong password: %d", r.StatusCode)
	}
	if r := b.post("/login", b.base, good); r.StatusCode != 204 || !b.cookie.HttpOnly || !b.cookie.Secure ||
		b.cookie.SameSite != http.SameSiteStrictMode || !strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("login: %v %+v", r, b.cookie)
	}
	if _, _, code := b.ws("https://evil.example"); code != 403 {
		t.Errorf("the socket from another site: %d", code)
	}
	c, r, code := b.ws(b.base)
	if code != 101 {
		t.Fatalf("socket: %d", code)
	}
	if m := readMsg(t, c, r, "hello"); m["version"] != "v9" {
		t.Errorf("hello %v", m)
	}
	readMsg(t, c, r, "state")
	sendFrame(c, `{"type":"cmd","id":"1","name":"x"}`)
	if m := readMsg(t, c, r, "result"); m["id"] != "1" || m["ok"] != true ||
		m["data"].(map[string]any)["by"] != "root (127.0.0.1)" {
		t.Errorf("result %v", m)
	}
	sendFrame(c, `{"type":"input","kind":"move"}`)
	if in := <-k.inputs; !strings.Contains(in, "move") {
		t.Error(in)
	}
	sendFrame(c, `{"type":"cmd","id":"2","name":"frame"}`)
	for {
		if op, p := readFrame(t, c, r); op == opBinary {
			if len(p) != 70000 {
				t.Errorf("frame of %d bytes", len(p))
			}
			break
		}
	}

	// Another password and another port: the page is out, and the old
	// password with it.
	a2, err := a.WithPassword("yonetici", "başka-parola")
	if err != nil || a2.Default {
		t.Fatal(a2.Default, err)
	}
	if a2, err = a2.WithPorts(freePort(t), a.SSH); err != nil {
		t.Fatal(err)
	}
	if err := s.Use(a2); err != nil {
		t.Fatal(err)
	}
	<-k.left
	if b.post("/login", b.base, good) != nil {
		t.Error("the old port still answers")
	}
	b.base = "https://127.0.0.1:" + strconv.Itoa(a2.Panel)
	if _, _, code := b.ws(b.base); code != 401 {
		t.Errorf("the old session still counts: %d", code)
	}
	if r := b.post("/login", b.base, good); r.StatusCode != 401 {
		t.Errorf("the old password: %d", r.StatusCode)
	}
	if r := b.post("/login", b.base, `{"user":"yonetici","password":"başka-parola"}`); r.StatusCode != 204 {
		t.Errorf("the new password: %d", r.StatusCode)
	}
}

func TestPanel_ShutsOutAfterFive(t *testing.T) {
	_, _, b, _ := startPanel(t)
	for i := range maxWrong {
		if r := b.post("/login", b.base, `{"user":"root","password":"x"}`); r == nil || r.StatusCode != 401 {
			t.Fatalf("try %d: %v", i, r)
		}
	}
	if r := b.post("/login", b.base, `{"user":"root","password":"`+DefaultPassword+`"}`); r != nil {
		t.Errorf("after five wrong ones the right one answers %d", r.StatusCode)
	}
}

func TestGuard(t *testing.T) {
	g := newGuard()
	g.own = func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")} }
	now := time.Now()
	g.now = func() time.Time { return now }
	allow, err := ParseAllow("172.20.0.0/24, 172.16.0.9")
	if err != nil {
		t.Fatal(err)
	}
	g.set(allow)
	for a, want := range map[string]bool{"192.168.1.9": true, "::ffff:192.168.1.9": true, "172.20.0.4": true,
		"172.16.0.9": true, "172.16.0.10": false, "8.8.8.8": false, "192.168.2.1": false} {
		if got := g.admits(netip.MustParseAddr(a)); got != want {
			t.Errorf("admits(%s) = %v", a, got)
		}
	}
	a := netip.MustParseAddr("192.168.1.9")
	for range maxWrong {
		g.failed(a)
	}
	if g.admits(a) || !g.admits(netip.MustParseAddr("192.168.1.10")) {
		t.Error("the wrong one is shut out")
	}
	now = now.Add(banFor + time.Second)
	if !g.admits(a) {
		t.Error("shut out for good")
	}
	for _, bad := range []string{"0.0.0.0/0", "10.0.0.0/7", "x", "fe80::/64"} {
		if _, err := ParseAllow(bad); err == nil {
			t.Errorf("ParseAllow(%q) took it", bad)
		}
	}
}

func TestControl(t *testing.T) {
	old := ctlPath
	ctlPath = filepath.Join(t.TempDir(), "ctl")
	t.Cleanup(func() { ctlPath = old })
	s, _, _, _ := startPanel(t)
	go s.ServeControl()
	for range 100 {
		if _, err := os.Stat(ctlPath); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fi, err := os.Stat(ctlPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket %v %v", fi, err)
	}
	var out bytes.Buffer
	if done, err := control([]string{"reboot"}, &out); !done || err != nil || out.String() != "Done.\n" {
		t.Errorf("reboot: %v %v %q", done, err, out.String())
	}
	out.Reset()
	if _, err := control([]string{"status"}, &out); err != nil || !strings.Contains(out.String(), `"version": "v9"`) {
		t.Errorf("status: %v %s", err, out.String())
	}
	if d, err := askWith("update.file", map[string]bool{"idle": true}, strings.NewReader("12345")); err != nil || string(d) != `"v5-true"` {
		t.Errorf("update over SSH: %s %v", d, err)
	}
	// A picture has no page to go to.
	if _, err := ask("frame", nil); err == nil {
		t.Error("a frame was sent to no one")
	}
	if done, _ := control([]string{"password"}, io.Discard); done {
		t.Error("the account is not the kiosk's to change")
	}
}

func TestAccount(t *testing.T) {
	inTemp(t)
	a := Load()
	if a.User != "root" || !a.Default || a.Panel != 1166 || a.SSH != 1165 || !a.Check("root", DefaultPassword) {
		t.Fatalf("a new kiosk has %+v", a)
	}
	var saved Account
	save := func(a Account) error { saved = a; _, err := Save(a, true); return err }
	var out bytes.Buffer
	if err := cli([]string{"password"}, strings.NewReader("yeni-parola\nyeni-parola\n"), &out, save); err != nil {
		t.Fatal(err)
	}
	if got := Load(); got.Default || !got.Check("root", "yeni-parola") || got.Check("root", DefaultPassword) {
		t.Errorf("after password: %+v", got)
	}
	if strings.Contains(out.String(), "yeni-parola") {
		t.Error("the password was printed")
	}
	if err := cli([]string{"ports", "8443", "2200"}, nil, &out, save); err != nil || saved.Panel != 8443 || saved.SSH != 2200 {
		t.Errorf("ports: %v %+v", err, saved)
	}
	for _, bad := range [][]string{{"ports", "80", "80"}, {"ports", "0", "1"}, {"ports", "2222", "9"}, {"user", "a:b"}, {"nope"}} {
		if err := cli(bad, nil, io.Discard, save); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if err := cli([]string{"password"}, strings.NewReader("abcdef\nabcdeg\n"), io.Discard, save); err == nil {
		t.Error("two different passwords were taken")
	}
	if got := Load(); got.Panel != 8443 || !got.Check("root", "yeni-parola") {
		t.Errorf("kept %+v", got)
	}
	if b, _ := os.ReadFile(dataPath); bytes.Contains(b, []byte("yeni-parola")) {
		t.Error("the password itself is on the disk")
	}
}
