// Package push delivers notifications to phones: APNs for iOS, FCM for Android,
// or the log while developing (PUSH_MODE=log).
package push

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
)

// Message is one push to one device. The json form goes to the relay.
type Message struct {
	Platform string            `json:"platform"` // ios or android
	Token    string            `json:"token"`
	Title    string            `json:"title,omitempty"`
	Body     string            `json:"body,omitempty"`
	Badge    int               `json:"badge"`
	Collapse string            `json:"collapse,omitempty"` // c:<channel_id> or t:<root_id>; a newer push replaces the older one
	Clear    bool              `json:"clear,omitempty"`    // remove the shown notifications of Collapse, show nothing new
	Data     map[string]string `json:"data,omitempty"`
}

// Sender delivers one push. ErrBadToken means the app is gone from that device
// and the token must be dropped.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

var ErrBadToken = errors.New("push token is no longer valid")

// Log writes pushes to the log instead of sending them.
type Log struct{}

func (Log) Send(_ context.Context, m Message) error {
	slog.Info("push", "platform", m.Platform, "collapse", m.Collapse, "clear", m.Clear, "title", m.Title, "badge", m.Badge)
	return nil
}

// Direct sends with this server's own APNs and FCM keys. A nil sender means that
// platform is not set up.
type Direct struct {
	IOS     Sender
	Android Sender
}

func (d Direct) Send(ctx context.Context, m Message) error {
	var s Sender
	switch m.Platform {
	case "ios":
		s = d.IOS
	case "android":
		s = d.Android
	}
	if s == nil {
		return fmt.Errorf("push for %s is not set up", m.Platform)
	}
	return s.Send(ctx, m)
}
