package server

import (
	"fmt"
	"testing"
)

// A private channel's name shows to nobody else and blocks no name; public names stay unique.
func TestPrivateChannelNames(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	createChannel(t, srv, admin, "acquisition-talks", "private")

	createChannel(t, srv, bob, "Acquisition-Talks", "private")  // not 409: bob does not know that channel
	createChannel(t, srv, admin, "acquisition-talks", "public") // bob's private channel blocks no name
	for _, kind := range []string{"public", "private"} {
		if code, out := call(t, srv, "POST", "/api/channels", bob, map[string]any{"name": "GENERAL", "kind": kind}); code != 409 {
			t.Fatalf("%s named like a public channel: %d %v", kind, code, out)
		}
	}
}

func TestReactionLimits(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	path := "/api/messages/" + send(t, srv, admin, general, "lunch?")["id"].(string) + "/reactions/"
	react := func(token, emoji string) int {
		code, _ := call(t, srv, "PUT", path+emoji, token, nil)
		return code
	}
	people := []string{admin}
	for i := range 2 {
		tok, _ := join(t, srv, admin, fmt.Sprintf("p%d@example.com", i))
		people = append(people, tok)
	}

	// 20 per person
	for i := range 20 {
		if code := react(admin, fmt.Sprintf("a%d", i)); code != 204 {
			t.Fatalf("reaction %d: %d", i, code)
		}
	}
	if code := react(admin, "a20"); code != 409 {
		t.Fatalf("21st reaction: %d", code)
	}
	if code := react(admin, "a0"); code != 204 {
		t.Fatalf("same reaction again: %d", code)
	}
	// 50 different emoji per message; joining one that is there always works
	for i := range 20 {
		react(people[1], fmt.Sprintf("b%d", i))
	}
	for i := range 10 {
		react(people[2], fmt.Sprintf("c%d", i))
	}
	if code := react(people[2], "c10"); code != 409 {
		t.Fatalf("51st emoji: %d", code)
	}
	if code := react(people[2], "a5"); code != 204 {
		t.Fatalf("joining an emoji that is there: %d", code)
	}
}

// Sync reads channel by channel, and still gives each message once, with its last rev, in rev order.
func TestSyncAcrossChannels(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	other := createChannel(t, srv, admin, "other", "private")
	call(t, srv, "POST", "/api/channels/"+other+"/members", admin, map[string]any{"user_id": bobID})
	hidden := createChannel(t, srv, admin, "hidden", "private")
	send(t, srv, admin, general, "before") // an empty log gives no reset; this gives a start rev
	_, out := call(t, srv, "GET", "/api/sync?since=0", bob, nil)
	since := out["rev"].(float64)

	want := map[string]bool{}
	var first string
	for i := range 4 {
		for _, ch := range []string{general, other} {
			id := send(t, srv, admin, ch, fmt.Sprint(i))["id"].(string)
			want[id] = true
			if first == "" {
				first = id
			}
		}
		send(t, srv, admin, hidden, "not for bob")
		// the first message changes again and again; its old changes must not fill a page
		call(t, srv, "PATCH", "/api/messages/"+first, admin, map[string]any{"body": fmt.Sprint("edit ", i)})
	}

	got := map[string]bool{}
	last := since
	for more := true; more; {
		code, out := call(t, srv, "GET", fmt.Sprintf("/api/sync?since=%d&limit=1", int64(last)), bob, nil)
		if code != 200 {
			t.Fatalf("sync: %d %v", code, out)
		}
		for _, c := range out["changes"].([]any) {
			c := c.(map[string]any)
			id := c["message"].(map[string]any)["id"].(string)
			if got[id] || !want[id] || c["rev"].(float64) <= last {
				t.Fatalf("change %v after rev %v, seen %v", c, last, got)
			}
			got[id], last = true, c["rev"].(float64)
		}
		more = out["has_more"] == true
	}
	if len(got) != len(want) {
		t.Fatalf("got %d messages, want %d", len(got), len(want))
	}
}
