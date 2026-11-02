// Package mailtest is a fake smtp server for tests: no tls, no auth, it keeps every mail.
package mailtest

import (
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
)

type Server struct {
	Host  string
	Port  int
	Mails chan string // the DATA part of each mail

	mu     sync.Mutex
	reject string
}

// Reject makes RCPT get answer from now on, like "550 no such user".
func (s *Server) Reject(answer string) {
	s.mu.Lock()
	s.reject = answer
	s.mu.Unlock()
}

func (s *Server) rejecting() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reject
}

func New(t testing.TB) *Server {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	a := ln.Addr().(*net.TCPAddr)
	s := &Server{Host: "127.0.0.1", Port: a.Port, Mails: make(chan string, 10)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(textproto.NewConn(c))
		}
	}()
	return s
}

func (s *Server) serve(c *textproto.Conn) {
	defer c.Close()
	c.PrintfLine("220 fake smtp")
	for {
		line, err := c.ReadLine()
		if err != nil {
			return
		}
		switch cmd := strings.ToUpper(strings.Fields(line + " x")[0]); {
		case cmd == "RCPT" && s.rejecting() != "":
			c.PrintfLine("%s", s.rejecting())
		case cmd == "DATA":
			c.PrintfLine("354 go on")
			b, err := c.ReadDotBytes()
			if err != nil {
				return
			}
			s.Mails <- string(b)
			c.PrintfLine("250 kept")
		case cmd == "QUIT":
			c.PrintfLine("221 bye")
			return
		default: // EHLO, MAIL, RCPT, RSET, NOOP
			c.PrintfLine("250 ok")
		}
	}
}
