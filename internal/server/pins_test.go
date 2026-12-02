package server

import "testing"

func TestPins(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	carol, _ := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	id := send(t, srv, admin, general, "read this first")["id"].(string)
	pinned := func(token, channel string) []any {
		t.Helper()
		code, out := call(t, srv, "GET", "/api/channels/"+channel+"/pins", token, nil)
		if code != 200 {
			t.Fatalf("pins: %d %v", code, out)
		}
		return out["messages"].([]any)
	}

	// twice is one pin, one change; the message carries who pinned it
	for range 2 {
		if code, _ := call(t, srv, "PUT", "/api/messages/"+id+"/pin", admin, nil); code != 204 {
			t.Fatalf("pin: %d", code)
		}
	}
	if list := pinned(bob, general); len(list) != 1 || list[0].(map[string]any)["pinned_by"] != me["id"] {
		t.Fatalf("pinned: %v", list)
	}
	var changes int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM changes WHERE message_id = ?1", id).Scan(&changes)
	if changes != 2 { // send, pin
		t.Fatalf("changes: %d", changes)
	}

	// any member unpins
	if code, _ := call(t, srv, "DELETE", "/api/messages/"+id+"/pin", bob, nil); code != 204 || len(pinned(admin, general)) != 0 {
		t.Fatalf("unpin: %d", code)
	}
	_, out := call(t, srv, "GET", "/api/messages/"+id, admin, nil)
	if out["message"].(map[string]any)["pinned_by"] != nil {
		t.Fatalf("after unpin: %v", out)
	}

	// a public channel shows its pins, but only members pin
	random := createChannel(t, srv, admin, "random", "public")
	other := send(t, srv, admin, random, "hi")["id"].(string)
	if code, _ := call(t, srv, "PUT", "/api/messages/"+other+"/pin", bob, nil); code != 403 {
		t.Fatalf("pin without joining: %d", code)
	}
	if len(pinned(bob, random)) != 0 {
		t.Fatal("pins of a public channel")
	}

	// a dm is hidden from the rest
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	d := send(t, srv, admin, dm["id"].(string), "between us")["id"].(string)
	if code, _ := call(t, srv, "PUT", "/api/messages/"+d+"/pin", bob, nil); code != 204 {
		t.Fatalf("pin in a dm: %d", code)
	}
	if code, _ := call(t, srv, "PUT", "/api/messages/"+d+"/pin", carol, nil); code != 404 {
		t.Fatalf("pin in someone else's dm: %d", code)
	}
	if code, _ := call(t, srv, "GET", "/api/channels/"+dm["id"].(string)+"/pins", carol, nil); code != 404 {
		t.Fatalf("pins of someone else's dm: %d", code)
	}

	// a deleted message loses its pin and takes no new one
	call(t, srv, "PUT", "/api/messages/"+id+"/pin", admin, nil)
	if code, _ := call(t, srv, "DELETE", "/api/messages/"+id, admin, nil); code != 204 || len(pinned(admin, general)) != 0 {
		t.Fatal("deleted message pinned")
	}
	if code, _ := call(t, srv, "PUT", "/api/messages/"+id+"/pin", admin, nil); code != 404 {
		t.Fatalf("pin a deleted message: %d", code)
	}
}

func TestPinLimit(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	for range 100 {
		call(t, srv, "PUT", "/api/messages/"+send(t, srv, admin, general, "x")["id"].(string)+"/pin", admin, nil)
	}
	id := send(t, srv, admin, general, "one more")["id"].(string)
	if code, out := call(t, srv, "PUT", "/api/messages/"+id+"/pin", admin, nil); code != 409 || out["error"] != "too_many_pins" {
		t.Fatalf("over the limit: %d %v", code, out)
	}
}
