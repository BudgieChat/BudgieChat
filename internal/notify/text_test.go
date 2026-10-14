package notify

import "testing"

func TestPushText(t *testing.T) {
	dm := Push{DM: true, SenderName: "Ada"}
	ch := Push{ChannelName: "general", SenderName: "Ada"}
	tests := []struct {
		content     string
		p           Push
		title, body string
	}{
		{"full", dm, "Ada", "lunch?"},
		{"full", ch, "#general", "Ada: lunch?"},
		{"sender", dm, "Ada", "New message"},
		{"sender", ch, "#general", "Ada: New message"},
		{"none", dm, "New message", ""},
		{"none", ch, "New message", ""},
	}
	for _, tt := range tests {
		title, body := pushText(tt.content, tt.p, "lunch?")
		if title != tt.title || body != tt.body {
			t.Errorf("%s %v: got %q %q", tt.content, tt.p.DM, title, body)
		}
	}
}
