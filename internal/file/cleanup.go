package file

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/budgiechat/budgiechat/store"
)

// staleUpload is when an upload that has not finished is dead. It must be past
// the body deadline of the biggest file upload.max_file_mb allows (205 minutes
// for 2 GB), or cleanup deletes uploads that are still running.
const staleUpload = 4 * time.Hour

// Cleanup deletes uploads stuck past staleUpload (a crash or a lost client) and
// attachments that no message used for a day, and gives their bytes back. Run it hourly.
func Cleanup(ctx context.Context, st store.Store, stores Stores) error {
	now := time.Now()
	freed, err := st.Files().FreeStale(ctx, now.Add(-staleUpload), now.Add(-24*time.Hour))
	if err != nil {
		return err
	}
	stores.Remove(ctx, freed...)
	return nil
}

// lostFor is how long a file no row knows waits in lost/ before it is deleted:
// long enough to notice a restore went wrong and restore again.
const lostFor = 30 * 24 * time.Hour

// Reconcile sets storage_used to the real sum of file sizes, moves files no row
// knows to lost/ (and back when a row knows them again), drops old tmp files,
// and reports when the db and DATA_DIR still disagree. It runs at start and
// nightly.
func Reconcile(ctx context.Context, st store.Store, d Disk) (dbBytes, diskBytes int64, err error) {
	if err := sweep(ctx, st, d, time.Now()); err != nil {
		return 0, 0, err
	}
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

// SkipUsedIDs moves the files id sequence past every id on disk. Restoring an
// older database winds it back, and a new upload must not get the id, and so
// the bytes, of a file another copy of the database knows. Run it before serving.
func SkipUsedIDs(ctx context.Context, st store.Store, d Disk) error {
	stored, tmp, lost, err := d.list()
	if err != nil {
		return err
	}
	var top int64
	for _, m := range []map[int64]time.Time{stored, tmp, lost} {
		for id := range m {
			top = max(top, id)
		}
	}
	if top == 0 {
		return nil
	}
	return st.Files().SkipIDs(ctx, top)
}

// sweep handles files the db does not know. They come from a crash between a
// commit and the file delete, or from a database restored to an older copy;
// the second is not garbage, so nothing is deleted at once. A stored file a
// day old that no row knows moves to lost/; a lost file that a row knows again
// (a newer copy restored) moves back; a lost file nobody claims for lostFor
// is deleted. A day keeps an upload being confirmed right now out of it.
func sweep(ctx context.Context, st store.Store, d Disk, now time.Time) error {
	stored, tmp, lost, err := d.list()
	if err != nil {
		return err
	}
	var ask []int64
	for id, mod := range stored {
		if now.Sub(mod) > 24*time.Hour {
			ask = append(ask, id)
		}
	}
	for id := range lost {
		ask = append(ask, id)
	}
	known, err := st.Files().Known(ctx, ask)
	if err != nil {
		return err
	}
	var moved, back, deleted int
	for id, mod := range lost {
		switch {
		case slices.Contains(known, id):
			if err := rename(d.lost(id), d.path(Key(id))); err != nil {
				slog.Warn("lost file not moved back", "id", id, "err", err)
				continue
			}
			back++
		case now.Sub(mod) > lostFor:
			if err := os.Remove(d.lost(id)); err == nil {
				deleted++
			}
		}
	}
	for id, mod := range stored {
		if now.Sub(mod) <= 24*time.Hour || slices.Contains(known, id) {
			continue
		}
		if err := rename(d.path(Key(id)), d.lost(id)); err != nil {
			slog.Warn("file not moved to lost", "id", id, "err", err)
			continue
		}
		os.Chtimes(d.lost(id), now, now) // lostFor counts from here
		moved++
	}
	for id, mod := range tmp {
		if now.Sub(mod) > staleUpload {
			os.Remove(d.tmp(id)) // the tmp file only, never a stored file of the same id
		}
	}
	if moved+back+deleted > 0 {
		slog.Warn("files the db does not know", "moved_to_lost", moved, "moved_back", back, "deleted_from_lost", deleted,
			"dir", filepath.Join(d.Dir, "lost"))
	}
	return nil
}
