package push

import (
	"context"
	"net/http"
	"os"
	"time"
)

// DirectFromEnv sets up the platforms whose keys are in the environment:
// APNS_KEY_FILE, APNS_KEY_ID, APNS_TEAM_ID, APNS_TOPIC (APNS_SANDBOX for dev builds)
// and FCM_CREDENTIALS_FILE. The chat server in direct mode and the relay use it.
func DirectFromEnv(ctx context.Context) (Direct, error) {
	var d Direct
	if f := os.Getenv("APNS_KEY_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return d, err
		}
		key, err := ParseP8(b)
		if err != nil {
			return d, err
		}
		host := "https://api.push.apple.com"
		if os.Getenv("APNS_SANDBOX") != "" {
			host = "https://api.sandbox.push.apple.com"
		}
		d.IOS = &APNs{Host: host, Topic: os.Getenv("APNS_TOPIC"), KeyID: os.Getenv("APNS_KEY_ID"),
			TeamID: os.Getenv("APNS_TEAM_ID"), Key: key, Client: &http.Client{Timeout: 10 * time.Second}}
	}
	if f := os.Getenv("FCM_CREDENTIALS_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return d, err
		}
		fcm, err := FCMFromJSON(ctx, b)
		if err != nil {
			return d, err
		}
		d.Android = fcm
	}
	return d, nil
}
