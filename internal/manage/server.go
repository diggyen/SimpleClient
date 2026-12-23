package manage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"regexp"
	"strconv"
	"sync"
	"time"
)

//go:embed web
var web embed.FS

const (
	cookieName  = "__Host-sc"
	sessionIdle = 30 * time.Minute
	sessionMax  = 12 * time.Hour
	cmdWithin   = 30 * time.Second
	stateEvery  = time.Second // at most
)

// Kiosk is what the panel manages: the UI implements it. Its methods are
// called from the panel's goroutines, and must take the UI's lock themselves.
type Kiosk interface {
	// Hello and State are the messages of those types, without "type".
	Hello() map[string]any
	State() map[string]any
	// Command carries out one command of v's. after, if not nil, runs once
	// the answer is on its way: a restart, say.
	Command(ctx context.Context, v *Visitor, name string, args json.RawMessage) (data any, after func(), err error)
	// Update installs an update that was sent, size bytes or -1, with the
	// SHA-256 sum unless that is "", and restarts into it: at once, or once no
	// one is in a session. It returns the version.
	Update(ctx context.Context, body io.Reader, size int64, sum string, whenIdle bool) (string, error)
	// Input is a viewer's mouse or keyboard.
	Input(v *Visitor, raw json.RawMessage)
	// Arrived and Left: a view, and a log being followed, end with the page.
	Arrived(v *Visitor)
	Left(v *Visitor)
}

// Visitor is one page of the panel, open in a browser.
type Visitor struct {
	By   string // the user, and the address they are at
	From netip.Addr
	conn *conn
}

// Frame sends one screen frame, and waits until it is on its way.
func (v *Visitor) Frame(p []byte) error {
	if v.conn == nil {
		return errNoPage
	}
	return v.conn.write(opBinary, p)
}

// errNoPage is a command from the shell asking for what only a page can show.
var errNoPage = errors.New("manage: only in the panel")

// Page reports whether v is a page, and not a command over SSH.
func (v *Visitor) Page() bool { return v.conn != nil }

// Send sends a message of type kind.
func (v *Visitor) Send(kind string, m map[string]any) error {
	if v.conn == nil {
		return errNoPage
	}
	return v.conn.send(kind, m)
}

// Server is the panel.
type Server struct {
	kiosk     Kiosk
	installed bool
	guard     *guard
	ssh       *sshServer

	mu       sync.Mutex
	account  Account
	http     *http.Server
	sessions map[[32]byte]*session
	visitors map[*Visitor]*session
	hashing  chan struct{} // one password at a time: a kiosk's CPU is slow
}

type session struct {
	key         [32]byte
	from        netip.Addr
	began, seen time.Time
}

// New returns the panel of k; nothing listens before Use.
func New(k Kiosk, installed bool) *Server {
	g := newGuard()
	return &Server{
		kiosk: k, installed: installed, guard: g, ssh: newSSH(g, installed),
		sessions: map[[32]byte]*session{}, visitors: map[*Visitor]*session{},
		hashing: make(chan struct{}, 1),
	}
}

// Use puts an account in effect, and has the panel listen at its port. Every
// session of the account before ends; SSH stays as open as it was. A port
// that cannot be had leaves everything as it is.
func (s *Server) Use(a Account) error {
	if !a.Set() {
		return ErrUser
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.http
	if old == nil || a.Panel != s.account.Panel {
		if err := s.listen(a.Panel); err != nil {
			return err
		}
	} else {
		old = nil
	}
	s.account = a
	s.guard.set(a.Allow)
	clear(s.sessions)
	for v := range s.visitors {
		v.conn.close()
	}
	if old != nil {
		_ = old.Close()
	}
	return s.ssh.use(a)
}

// listen starts the web server at port. Called with mu.
func (s *Server) listen(port int) error {
	cert, err := certificate(s.installed)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp4", ":"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert},
			NextProtos: []string{"http/1.1"}},
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
	s.http = srv
	go func() {
		err := srv.ServeTLS(guarded{l, s.guard}, "", "")
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("panel: %v", err)
		}
	}()
	log.Printf("panel: listening on %s, certificate %s", l.Addr(), fingerprint(cert))
	return nil
}

// Account returns the account in effect.
func (s *Server) Account() Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.account
}

// SetAllow changes the networks let in, for now; the caller keeps them.
func (s *Server) SetAllow(allow []netip.Prefix) Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.account.Allow = allow
	s.guard.set(allow)
	return s.account
}

// Admits reports whether an address could still connect with allow in effect.
func Admits(allow []netip.Prefix, a netip.Addr) bool {
	g := newGuard()
	g.set(allow)
	return g.admits(a)
}

// CheckAgain reports whether password is the account's, asked of a visitor
// about to change it. A wrong one counts as at the login.
func (s *Server) CheckAgain(v *Visitor, password string) bool {
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	a := s.Account()
	if !s.guard.admits(v.From) || !a.Check(a.User, password) {
		s.guard.failed(v.From)
		return false
	}
	return true
}

// HangUp ends every page's connection; its session goes on.
func (s *Server) HangUp() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for v := range s.visitors {
		v.conn.close()
	}
}

// OpenSSH opens the SSH server to the account for d, CloseSSH shuts it, and
// SSH is its part of the state.
func (s *Server) OpenSSH(d time.Duration) error { return s.ssh.open(s.Account(), d) }
func (s *Server) CloseSSH()                     { s.ssh.close() }
func (s *Server) SSH() map[string]any           { return s.ssh.state() }

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	page := func(name, kind string) http.HandlerFunc {
		b, err := web.ReadFile("web/" + name)
		if err != nil {
			panic(err)
		}
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write(b)
		}
	}
	mux.HandleFunc("GET /{$}", page("index.html", "text/html; charset=utf-8"))
	mux.HandleFunc("GET /app.js", page("app.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /style.css", page("style.css", "text/css; charset=utf-8"))
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /ws", s.serveWS)
	mux.HandleFunc("POST /update", s.update)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "+
			"img-src 'self' blob:; connect-src 'self' wss://"+cspHost(r.Host)+"; form-action 'self'; "+
			"base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

// cspHost is the Host header, if it can be put in a policy as it is.
func cspHost(h string) string {
	for _, c := range h {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == ':' || c == '-') {
			return "invalid"
		}
	}
	return h
}

func reqAddr(r *http.Request) netip.Addr {
	p, _ := netip.ParseAddrPort(r.RemoteAddr)
	return p.Addr().Unmap()
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	from := reqAddr(r)
	if !sameOrigin(r) || !s.guard.admits(from) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var in struct{ User, Password string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	select {
	case s.hashing <- struct{}{}:
	case <-r.Context().Done():
		return
	}
	// Checked again now that it is this one's turn: those that waited with
	// it may have used the tries up.
	ok := s.guard.admits(from) && s.Account().Check(in.User, in.Password)
	if !ok {
		if s.guard.failed(from) {
			log.Printf("panel: %s shut out: too many wrong passwords", from)
		}
	}
	<-s.hashing
	if !ok {
		log.Printf("panel: wrong user name or password from %s", from)
		http.Error(w, "wrong", http.StatusUnauthorized)
		return
	}
	s.guard.passed(from)
	log.Printf("panel: %s logged in from %s", in.User, from)
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		http.Error(w, "no randomness", http.StatusInternalServerError)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(b[:])
	now := time.Now()
	ses := &session{key: sha256.Sum256([]byte(token)), from: from, began: now, seen: now}
	s.mu.Lock()
	for k, o := range s.sessions {
		if o.over(now) {
			delete(s.sessions, k)
		}
	}
	s.sessions[ses.key] = ses
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}

func (o *session) over(now time.Time) bool {
	return now.Sub(o.seen) > sessionIdle || now.Sub(o.began) > sessionMax
}

// session is the session of a request, or nil. It belongs to the address it
// was made at.
func (s *Server) session(r *http.Request) *session {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.sessions[sha256.Sum256([]byte(c.Value))]
	if o == nil || o.from != reqAddr(r) || o.over(time.Now()) {
		return nil
	}
	o.seen = time.Now()
	return o
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if o := s.session(r); o != nil {
		s.mu.Lock()
		delete(s.sessions, o.key)
		for v, so := range s.visitors {
			if so == o {
				v.conn.close()
			}
		}
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

// maxUpdate is how large an update may be: twice what they are.
const maxUpdate = 1 << 30

var sumRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// update takes an update from a page, or from server/kiosk-push.sh.
func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	ses := s.session(r)
	switch {
	case !sameOrigin(r):
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	case ses == nil:
		http.Error(w, "log in first", http.StatusUnauthorized)
		return
	case !sumRE.MatchString(r.Header.Get("X-SHA256")) || r.ContentLength <= 0 || r.ContentLength > maxUpdate:
		http.Error(w, "X-SHA256 and a length are needed", http.StatusBadRequest)
		return
	}
	// Hundreds of megabytes, over whatever line there is: what ends it is no
	// longer the request's time but the update's own watch on it.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(time.Hour))
	_ = rc.SetWriteDeadline(time.Now().Add(time.Hour + time.Minute))
	log.Printf("panel: an update of %d MB from %s", r.ContentLength>>20, ses.from)
	tag, err := s.kiosk.Update(r.Context(), http.MaxBytesReader(w, r.Body, maxUpdate), r.ContentLength,
		r.Header.Get("X-SHA256"), r.Header.Get("X-When") == "idle")
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	_, _ = io.WriteString(w, tag+"\n")
}

type command struct {
	Type string          `json:"type"`
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ses := s.session(r)
	if ses == nil {
		http.Error(w, "log in first", http.StatusUnauthorized)
		return
	}
	c, err := upgrade(w, r)
	if err != nil {
		return
	}
	defer c.close()
	v := &Visitor{By: s.Account().User + " (" + ses.from.String() + ")", From: ses.from, conn: c}
	s.mu.Lock()
	if s.sessions[ses.key] != ses || len(s.visitors) >= 8 {
		s.mu.Unlock()
		return
	}
	s.visitors[v] = ses
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.visitors, v)
		s.mu.Unlock()
		s.kiosk.Left(v)
	}()
	if c.send("hello", s.kiosk.Hello()) != nil {
		return
	}
	s.kiosk.Arrived(v)
	kick := make(chan struct{}, 1)
	go s.report(ctx, ses, c, kick)

	// Commands run one at a time, in order; input goes past them, or a
	// viewer's mouse would wait for a test sound to end.
	cmds := make(chan command, 16)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-cmds:
				log.Printf("panel: %s, as asked by %s", m.Name, v.By)
				cctx, done := context.WithTimeout(ctx, cmdWithin)
				data, after, err := s.kiosk.Command(cctx, v, m.Name, m.Args)
				done()
				out := map[string]any{"id": m.ID, "ok": err == nil}
				if err != nil {
					out["error"] = err.Error()
				}
				if data != nil {
					out["data"] = data
				}
				_ = c.send("result", out)
				if after != nil {
					after()
				}
				select {
				case kick <- struct{}{}:
				default:
				}
			}
		}
	}()
	for {
		b, err := c.read()
		if err != nil {
			return
		}
		var m command
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		s.mu.Lock()
		ses.seen = time.Now()
		s.mu.Unlock()
		switch m.Type {
		case "input":
			s.kiosk.Input(v, b)
		case "cmd":
			select {
			case cmds <- m:
			default:
				_ = c.send("result", map[string]any{"id": m.ID, "ok": false, "error": "busy"})
			}
		}
	}
}

// report sends the state as it changes, and pings; it ends the page when its
// session is over.
func (s *Server) report(ctx context.Context, ses *session, c *conn, kick <-chan struct{}) {
	var last map[string]any
	pinged := time.Now()
	for {
		if st := s.kiosk.State(); !reflect.DeepEqual(st, last) {
			if c.send("state", st) != nil {
				c.close()
				return
			}
			last = st
		}
		select {
		case <-ctx.Done():
			return
		case <-kick:
		case <-time.After(stateEvery):
		}
		s.mu.Lock()
		over := s.sessions[ses.key] != ses || ses.over(time.Now())
		s.mu.Unlock()
		if over || (time.Since(pinged) > pingEvery && c.write(opPing, nil) != nil) {
			c.close()
			return
		}
		if time.Since(pinged) > pingEvery {
			pinged = time.Now()
		}
	}
}
