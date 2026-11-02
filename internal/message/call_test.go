package message

import (
	"context"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

// a busy server keeps pubMu for a while, and the line still has its whole time after that
func TestCallLineLimitStartsWithItsTurn(t *testing.T) {
	old := callLineWithin
	callLineWithin = 500 * time.Millisecond
	t.Cleanup(func() { callLineWithin = old })
	h, _, admin, channels := fixture(t, 1)

	h.pubMu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- h.WriteCall(context.Background(), admin.WorkspaceID, channels[0], model.CallLine{Event: "started", By: admin.UserID})
	}()
	time.Sleep(600 * time.Millisecond)
	h.pubMu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
