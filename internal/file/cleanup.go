package file

import (
	"context"
	"log/slog"
	"time"

	"github.com/budgiechat/budgiechat/store"
)

// Cleanup deletes uploads stuck for an hour (a crash or a lost client) and
// attachments that no message used for a day, and gives their bytes back. Run it hourly.
func Cleanup(ctx context.Context, st store.Store, d Disk) error {
	now := time.Now()
	ids, err := st.Files().FreeStale(ctx, now.Add(-time.Hour), now.Add(-24*time.Hour))
	if err != nil {
		return err
	}
	d.Remove(ids...)
	return nil
}

// Reconcile sets storage_used to the real sum of file sizes and reports when
// the db and DATA_DIR disagree (after a restore, say). Run it nightly.
func Reconcile(ctx context.Context, st store.Store, d Disk) (dbBytes, diskBytes int64, err error) {
	if dbBytes, err = st.Files().Reconcile(ctx); err != nil {
		return 0, 0, err
	}
	if diskBytes, err = d.size(); err != nil {
		return 0, 0, err
	}
	if dbBytes != diskBytes {
		slog.Warn("files in the db and on disk differ", "db_bytes", dbBytes, "disk_bytes", diskBytes)
	}
	return dbBytes, diskBytes, nil
}
