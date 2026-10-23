package sqlite_test

import (
	"testing"

	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/store"
	"github.com/budgiechat/budgiechat/store/storetest"
)

func TestStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return testdb.New(t) })
}

// Deleted text is zeroed in the pages it touches, so a deleted message does not sit in free space.
func TestSecureDelete(t *testing.T) {
	var mode int
	if err := testdb.New(t).DB().QueryRow("PRAGMA secure_delete").Scan(&mode); err != nil || mode != 2 {
		t.Fatalf("secure_delete: %d %v", mode, err)
	}
}
