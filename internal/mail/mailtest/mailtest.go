// Package mailtest is a fake smtp server for tests: STARTTLS with its own
// certificate (mail.TestRoots trusts it), no auth, it keeps every mail.
package mailtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/mail"
)

type Server struct {
	Host  string
	Port  int
	Mails chan string // the DATA part of each mail

	mu     sync.Mutex
	reject string
	noTLS  bool
}

// Reject makes RCPT get answer from now on, like "550 no such user".
func (s *Server) Reject(answer string) {
	s.mu.Lock()
	s.reject = answer
	s.mu.Unlock()
}

// NoStartTLS stops offering STARTTLS, like an old server or someone in between.
func (s *Server) NoStartTLS() {
	s.mu.Lock()
	s.noTLS = true
	s.mu.Unlock()
}

func (s *Server) rejecting() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reject
}

func (s *Server) offersTLS() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.noTLS
}

var (
	certOnce sync.Once
	cert     tls.Certificate
)

// selfSigned makes one cert for 127.0.0.1 and puts it in mail.TestRoots.
func selfSigned(t testing.TB) tls.Certificate {
	certOnce.Do(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour),
			NotAfter: time.Now().Add(24 * time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := x509.ParseCertificate(der)
		pool := x509.NewCertPool()
		pool.AddCert(c)
		mail.TestRoots = pool
		cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	})
	return cert
}

func New(t testing.TB) *Server {
	tlsConf := &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}}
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
			go s.serve(c, tlsConf)
		}
	}()
	return s
}

func (s *Server) serve(raw net.Conn, tlsConf *tls.Config) {
	c := textproto.NewConn(raw)
	defer func() { c.Close() }()
	c.PrintfLine("220 fake smtp")
	secure := false
	for {
		line, err := c.ReadLine()
		if err != nil {
			return
		}
		switch cmd := strings.ToUpper(strings.Fields(line + " x")[0]); {
		// like smtp-relay.gmail.com
		case cmd == "EHLO" && strings.EqualFold(strings.TrimSpace(line[4:]), "localhost"):
			c.PrintfLine("421 4.7.0 Try again later, closing connection. (EHLO)")
			return
		case cmd == "EHLO" && !secure && s.offersTLS():
			c.PrintfLine("250-fake smtp")
			c.PrintfLine("250 STARTTLS")
		case cmd == "STARTTLS":
			c.PrintfLine("220 go ahead")
			c = textproto.NewConn(tls.Server(raw, tlsConf))
			secure = true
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
