package mail_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/mail"
	"github.com/budgiechat/budgiechat/internal/mail/mailtest"
)

func TestSend(t *testing.T) {
	srv := mailtest.New(t)
	c := mail.Config{Host: srv.Host, Port: srv.Port, From: "budgie@example.com"}
	if err := mail.Send(context.Background(), c, "ada@example.com", "Şifre sıfırlama", "line one\nçok uzun bir satır\n"); err != nil {
		t.Fatal(err)
	}
	m := <-srv.Mails
	for _, want := range []string{
		"From: budgie@example.com\n", "To: ada@example.com\n", "Subject: =?utf-8?q?=C5=9Eifre_s=C4=B1f=C4=B1rlama?=\n",
		"Content-Type: text/plain; charset=utf-8\n", "\n\nline one\n=C3=A7ok uzun bir sat=C4=B1r\n",
	} {
		if !strings.Contains(m, want) {
			t.Errorf("mail has no %q:\n%s", want, m)
		}
	}

	// the server's answer comes back as the error
	srv.Reject("550 no such user")
	if err := mail.Send(context.Background(), c, "nobody@example.com", "hi", "x"); err == nil || !strings.Contains(err.Error(), "no such user") {
		t.Errorf("rejected rcpt: %v", err)
	}
	if err := mail.Send(context.Background(), mail.Config{Port: 587}, "a@b.c", "hi", "x"); !errors.Is(err, mail.ErrNotSet) {
		t.Errorf("no host: %v", err)
	}
	if err := mail.Send(context.Background(), c, "a@b.c", "hi\r\nBcc: x@y.z", "x"); err == nil {
		t.Error("a subject with a header in it went out")
	}
}

// Off port 465 a server without STARTTLS gets no mail: it would go in plain text.
func TestSendWantsStartTLS(t *testing.T) {
	srv := mailtest.New(t)
	srv.NoStartTLS()
	c := mail.Config{Host: srv.Host, Port: srv.Port, From: "budgie@example.com"}
	if err := mail.Send(context.Background(), c, "ada@example.com", "hi", "x"); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("sent without tls: %v", err)
	}
	select {
	case m := <-srv.Mails:
		t.Fatalf("mail went out in plain text:\n%s", m)
	default:
	}
}
