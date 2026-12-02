// Package push delivers notifications to phones: APNs for iOS, FCM for Android,
// or the log while developing (PUSH_MODE=log).
package push

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
)

// Message is one push to one device. The json form goes to the relay.
type Message struct {
	Platform string            `json:"platform"` // ios or android
	Token    string            `json:"token"`
	Badge    int               `json:"badge"`
	Collapse string            `json:"collapse,omitempty"` // c:<channel_id> or t:<root_id>; a newer push replaces the older one
	Clear    bool              `json:"clear,omitempty"`    // remove the shown notifications of Collapse, show nothing new
	Data     map[string]string `json:"data,omitempty"`
	// RelaySecret goes to the relay in a header, with Data["workspace"] as the uid it proves
	RelaySecret string `json:"-"`
	// RelayKey goes to the relay in a header: the workspace's bdg_ key from Budgie Cloud
	RelayKey string `json:"-"`
}

// Sender delivers one push. ErrBadToken means the app is gone from that device
// and the token must be dropped.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

var ErrBadToken = errors.New("push token is no longer valid")

// ErrWrongApp is an ErrBadToken for a token of another app. A relay answers it
// as its own failure: a typo in its topic or project says this about every token.
var ErrWrongApp = fmt.Errorf("push token is for another app: %w", ErrBadToken)

// ErrUnavailable wraps a failure worth one more try: the service is busy or down
// for a moment (429, 5xx).
var ErrUnavailable = errors.New("push service unavailable")

// unavailable says if an http status is a moment's trouble rather than a bad push.
func unavailable(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

// Log writes pushes to the log instead of sending them. It is the default, so
// it leaves the title out: that would fill the journal with who wrote where.
type Log struct{}

func (Log) Send(_ context.Context, m Message) error {
	// data holds ids only, so it can go to the log
	slog.Info("push", "platform", m.Platform, "collapse", m.Collapse, "clear", m.Clear, "badge", m.Badge, "data", m.Data)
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
