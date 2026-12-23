package manage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"time"
)

// ctlPath is where sc-panel reaches the running kiosk, with the commands the
// panel has. Only root can open it, and only root is on the kiosk.
var ctlPath = "/run/sc-ctl.sock"

type ctlAnswer struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// ServeControl answers sc-panel, until the kiosk ends.
func (s *Server) ServeControl() {
	_ = os.Remove(ctlPath)
	l, err := net.Listen("unix", ctlPath)
	if err != nil {
		log.Printf("panel: %v", err)
		return
	}
	_ = os.Chmod(ctlPath, 0o600)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go s.control(c)
	}
}

func (s *Server) control(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(cmdWithin + 5*time.Second))
	in := bufio.NewReader(c)
	line, err := in.ReadBytes('\n')
	var m command
	if err != nil || json.Unmarshal(line, &m) != nil {
		return
	}
	var data any
	var after func()
	if m.Name == "update.file" {
		// The update itself follows the line.
		_ = c.SetDeadline(time.Now().Add(time.Hour))
		var a struct{ Idle bool }
		_ = json.Unmarshal(m.Args, &a)
		log.Printf("panel: an update over SSH")
		data, err = s.kiosk.Update(context.Background(), io.LimitReader(in, maxUpdate), -1, "", a.Idle)
	} else if m.Name == "state" {
		st := s.kiosk.State()
		st["hello"] = s.kiosk.Hello()
		data = st
	} else {
		log.Printf("panel: %s, as asked over SSH", m.Name)
		ctx, done := context.WithTimeout(context.Background(), cmdWithin)
		data, after, err = s.kiosk.Command(ctx, &Visitor{By: "SSH"}, m.Name, m.Args)
		done()
	}
	out := ctlAnswer{OK: err == nil}
	if err != nil {
		out.Error = err.Error()
	}
	if data != nil {
		out.Data, _ = json.Marshal(data)
	}
	_ = json.NewEncoder(c).Encode(out)
	if after != nil {
		after()
	}
}

// ask has the running kiosk carry out one command.
func ask(name string, args any) (json.RawMessage, error) { return askWith(name, args, nil) }

// askWith is ask, with a file to go with the command.
func askWith(name string, args any, file io.Reader) (json.RawMessage, error) {
	c, err := net.Dial("unix", ctlPath)
	if err != nil {
		return nil, errors.New("the kiosk is not running")
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(cmdWithin + 5*time.Second))
	a, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(c).Encode(command{Name: name, Args: a}); err != nil {
		return nil, err
	}
	if file != nil {
		_ = c.SetDeadline(time.Now().Add(time.Hour))
		// The kiosk hanging up early has said why: its answer is read all
		// the same.
		_, _ = io.Copy(c, file)
		_ = c.(*net.UnixConn).CloseWrite()
	}
	var out ctlAnswer
	if err := json.NewDecoder(c).Decode(&out); err != nil {
		return nil, err
	}
	if !out.OK {
		return nil, errors.New(out.Error)
	}
	return out.Data, nil
}
