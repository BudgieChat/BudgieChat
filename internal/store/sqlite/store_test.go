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
