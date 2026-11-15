package server

import (
	"testing"
)

func TestReadAndCounts(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	read := func(seq int) int {
		code, _ := call(t, srv, "POST", "/api/channels/"+general+"/read", bob, map[string]any{"seq": seq})
		return code
	}
	counts := func() (lastRead, mentions, threads, threadMentions float64) {
		g := channels(t, srv, bob)["general"]
		return g["last_read_seq"].(float64), g["mention_count"].(float64), g["thread_unread"].(float64), g["thread_mention_count"].(float64)
	}

	send(t, srv, admin, general, "hi")                 // seq 1
	send(t, srv, admin, general, "<@"+bobID+"> look")  // seq 2
	send(t, srv, admin, general, "<!channel> meeting") // seq 3
	if _, m, _, _ := counts(); m != 2 {
		t.Fatalf("mentions before reading: %v", m)
	}

	if read(2) != 204 {
		t.Fatal("read")
	}
	if last, m, _, _ := counts(); last != 2 || m != 1 {
		t.Fatalf("after reading 2: last %v, mentions %v", last, m)
	}
	// an older cursor from another device does not go back
	read(1)
	if last, _, _, _ := counts(); last != 2 {
		t.Fatalf("cursor went back to %v", last)
	}
	// a cursor past the end stops at last_seq
	read(99)
	if last, m, _, _ := counts(); last != 3 || m != 0 {
		t.Fatalf("after reading past the end: last %v, mentions %v", last, m)
	}

	// threads: bob follows because he replied; admin's reply with a mention is unread
	root := send(t, srv, admin, general, "plan?")["id"].(string)
	reply := func(token, body string) string {
		code, out := call(t, srv, "POST", "/api/channels/"+general+"/messages", token,
			map[string]any{"client_id": clientID(), "body": body, "parent_id": root})
		if code != 201 {
			t.Fatalf("reply: %d %v", code, out)
		}
		return out["id"].(string)
	}
	reply(bob, "mine")
	if _, _, th, thm := counts(); th != 0 || thm != 0 {
		t.Fatalf("after own reply: threads %v, thread mentions %v", th, thm)
	}
	first := reply(admin, "<@"+bobID+"> ok")
	last := reply(admin, "and more")
	if _, _, th, thm := counts(); th != 1 || thm != 1 {
		t.Fatalf("after admin's replies: threads %v, thread mentions %v", th, thm)
	}
	readThread := func(id string) {
		if code, _ := call(t, srv, "POST", "/api/threads/"+root+"/read", bob, map[string]any{"message_id": id}); code != 204 {
			t.Fatalf("read thread: %d", code)
		}
	}
	readThread(first)
	if _, _, th, thm := counts(); th != 1 || thm != 0 {
		t.Fatalf("after reading the mention: threads %v, thread mentions %v", th, thm)
	}
	readThread("9223372036854775807") // stops at the last reply
	readThread(first)                 // does not go back
	if _, _, th, _ := counts(); th != 0 {
		t.Fatalf("after reading all: threads %v", th)
	}

	// not a member: 404; a thread you do not follow: nothing happens
	random := createChannel(t, srv, admin, "random", "public")
	if code, _ := call(t, srv, "POST", "/api/channels/"+random+"/read", bob, map[string]any{"seq": 1}); code != 404 {
		t.Fatalf("read without joining: %d", code)
	}
	carol, _ := join(t, srv, admin, "carol@example.com")
	if code, _ := call(t, srv, "POST", "/api/threads/"+root+"/read", carol, map[string]any{"message_id": last}); code != 204 {
		t.Fatalf("read a thread you do not follow: %d", code)
	}
}
