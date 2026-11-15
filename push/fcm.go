package push

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// FCM sends data only messages with the HTTP v1 API. The app draws the notification
// itself, so a clear can remove it.
type FCM struct {
	Host      string // https://fcm.googleapis.com
	ProjectID string
	Tokens    oauth2.TokenSource
	Client    *http.Client
}

// FCMFromJSON reads a service account file of the Firebase project.
// Sends and token refreshes give up after 10 seconds: the worker sends one push
// at a time, so a stuck request would hold every push behind it.
func FCMFromJSON(ctx context.Context, b []byte) (*FCM, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	// the token source keeps this ctx and refreshes with its client
	ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
	creds, err := google.CredentialsFromJSONWithType(ctx, b, google.ServiceAccount, "https://www.googleapis.com/auth/firebase.messaging")
	if err != nil {
		return nil, err
	}
	return &FCM{Host: "https://fcm.googleapis.com", ProjectID: creds.ProjectID, Tokens: creds.TokenSource, Client: client}, nil
}

func (f *FCM) Send(ctx context.Context, m Message) error {
	tok, err := f.Tokens.Token()
	if err != nil {
		return err
	}
	data := map[string]string{"tag": m.Collapse, "badge": strconv.Itoa(m.Badge)}
	if m.Clear {
		data["clear"] = "1"
	}
	for k, v := range m.Data {
		data[k] = v
	}
	// a clear shows nothing; high priority without a visible notification makes FCM lower the app
	priority := "HIGH"
	if m.Clear {
		priority = "NORMAL"
	}
	body, _ := json.Marshal(map[string]any{"message": map[string]any{
		"token":   m.Token,
		"data":    data,
		"android": map[string]any{"priority": priority},
	}})
	req, err := http.NewRequestWithContext(ctx, "POST", f.Host+"/v1/projects/"+f.ProjectID+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err := f.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	// only the error code says the token is dead; a bare 404 is also what a wrong
	// project id gets, and that must not drop every Android token
	if strings.Contains(string(b), "SENDER_ID_MISMATCH") {
		return ErrWrongApp
	}
	// a 400 that names the token field is a malformed token
	if strings.Contains(string(b), "UNREGISTERED") || resp.StatusCode == http.StatusBadRequest && strings.Contains(string(b), `"message.token"`) {
		return ErrBadToken
	}
	if unavailable(resp.StatusCode) {
		return fmt.Errorf("fcm: %d %s: %w", resp.StatusCode, b, ErrUnavailable)
	}
	return fmt.Errorf("fcm: %d %s", resp.StatusCode, b)
}
