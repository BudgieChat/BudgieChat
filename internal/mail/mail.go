// Package mail sends plain text mail through the workspace's smtp server.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/budgiechat/budgiechat/internal/settings"
)

// Config is the smtp.* settings of a workspace.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
}

// ErrNotSet: the workspace has no smtp host or from address.
var ErrNotSet = errors.New("smtp is not set up")

func FromSettings(st *settings.Store, ws int64) Config {
	return Config{
		Host:     settings.Get[string](st, ws, "smtp.host"),
		Port:     settings.Get[int](st, ws, "smtp.port"),
		Username: settings.Get[string](st, ws, "smtp.username"),
		Password: settings.Get[string](st, ws, "smtp.password"),
		From:     settings.Get[string](st, ws, "smtp.from"),
	}
}

// TestRoots is for mailtest's certificate; nil means the system's roots.
var TestRoots *x509.CertPool

// Send sends one mail. It gives up after 20 seconds, or earlier if ctx ends.
func Send(ctx context.Context, c Config, to, subject, body string) error {
	if c.Host == "" || c.From == "" {
		return ErrNotSet
	}
	// they go into smtp lines and headers as they are
	if strings.ContainsAny(to+subject, "\r\n") {
		return errors.New("to and subject must be one line")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	tlsConf := &tls.Config{ServerName: c.Host, RootCAs: TestRoots}
	if c.Port == 465 {
		conn = tls.Client(conn, tlsConf)
	}
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer cl.Close()
	// net/smtp says "EHLO localhost" on its own, which smtp-relay.gmail.com refuses
	_, domain, _ := strings.Cut(c.From, "@")
	if err := cl.Hello(domain); err != nil {
		return err
	}
	if c.Port != 465 {
		// no plain text fallback: someone in between could drop the offer
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			return errors.New("the smtp server does not offer STARTTLS; use port 465 or a server with STARTTLS")
		}
		if err := cl.StartTLS(tlsConf); err != nil {
			return err
		}
	}
	if c.Username != "" {
		// PlainAuth refuses to send the password without tls, except to localhost
		if err := cl.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
			return err
		}
	}
	if err := cl.Mail(c.From); err != nil {
		return err
	}
	if err := cl.Rcpt(to); err != nil {
		return err
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(message(c, to, subject, body)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}

func message(c Config, to, subject, body string) []byte {
	id := make([]byte, 12)
	rand.Read(id)
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\n",
		c.From, to, mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), hex.EncodeToString(id), c.Host)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	q := quotedprintable.NewWriter(&b)
	q.Write([]byte(strings.ReplaceAll(body, "\n", "\r\n")))
	q.Close()
	return b.Bytes()
}
