package message

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/channel"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

const (
	jobTick      = time.Minute
	eraseBatch   = 20
	exportFor    = 24 * time.Hour
	exportTries  = 5
	reportsFor   = 30 * 24 * time.Hour // a closed report stays this long
	maxRetryWait = 6 * time.Hour
)

// erasePause is the least time between two batches: every open client gets an
// event per message and is dropped when it falls 64 behind. Tests shorten it.
var erasePause = 50 * time.Millisecond

// Jobs are the long jobs of this package, for main to run.
func (h *Handler) Jobs() map[string]func(context.Context) {
	return map[string]func(context.Context){
		"erasures": func(ctx context.Context) { loop(ctx, h.wakeErase, h.EraseDue) },
		"exports":  func(ctx context.Context) { loop(ctx, h.wakeExport, h.ExportDue) },
	}
}

// Wake makes the jobs look now instead of at the next tick.
func (h *Handler) Wake() {
	for _, c := range []chan struct{}{h.wakeErase, h.wakeExport} {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

func loop(ctx context.Context, wake <-chan struct{}, job func(context.Context) error) {
	t := time.NewTicker(jobTick)
	defer t.Stop()
	for {
		if err := job(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("job failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-t.C:
		}
	}
}

func retryIn(attempts int) time.Duration {
	return min(time.Minute<<min(attempts, 10), maxRetryWait)
}

// errStorage: the rows are gone, the bytes of some files are not yet.
var errStorage = errors.New("files not deleted")

// EraseDue goes on with the deletions whose time came. Each step finds what is
// left in the database, so one that stopped anywhere starts again safely.
func (h *Handler) EraseDue(ctx context.Context) error {
	due, err := h.st.Privacy().DueErasures(ctx, time.Now())
	if err != nil {
		return err
	}
	for _, e := range due {
		err := h.eraseAccount(ctx, e)
		if ctx.Err() != nil {
			return nil // the server stops; the next start goes on
		}
		if err == nil {
			slog.Info("account data deleted", "erasure", e.ID)
			continue
		}
		code := "internal"
		if errors.Is(err, errStorage) {
			code = "storage"
		}
		slog.Error("account data not deleted yet", "erasure", e.ID, "attempt", e.Attempts+1, "err", err)
		if err := h.st.Privacy().ErasureFailed(ctx, e.ID, code, time.Now().Add(retryIn(e.Attempts))); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) eraseAccount(ctx context.Context, e model.Erasure) error {
	p := h.st.Privacy()
	if err := h.dropExports(ctx); err != nil {
		return err
	}
	var after []byte
	for {
		list, err := p.UserMessages(ctx, e.WS, e.UserID, after, eraseBatch)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			break
		}
		after = list[len(list)-1].ClientID
		if err := h.eraseMessages(ctx, e, list, true); err != nil {
			return err
		}
	}
	for {
		list, err := p.BotMessages(ctx, e.WS, e.UserID, eraseBatch)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			break
		}
		if err := h.eraseMessages(ctx, e, list, false); err != nil {
			return err
		}
	}
	for last := int64(0); ; {
		list, err := p.UserReacted(ctx, e.WS, e.UserID, last, eraseBatch)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			break
		}
		last = list[len(list)-1].ID
		err = h.batch(ctx, e.WS, func(tx store.Store, change func(channel, id int64)) error {
			for _, m := range list {
				if err := tx.Privacy().DropReactions(ctx, e.UserID, m.ID); err != nil {
					return err
				}
				change(m.ChannelID, m.ID)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	// uploads no message used, and the avatar
	for {
		var n int
		err := h.st.Tx(ctx, func(tx store.Store) error {
			files, err := tx.Files().FreeForUser(ctx, e.WS, e.UserID, eraseBatch)
			n = len(files)
			if err == nil {
				err = tx.Privacy().QueueFiles(ctx, e.ID, files)
			}
			return err
		})
		if err != nil {
			return err
		}
		if n == 0 {
			break
		}
	}
	left, err := p.DropTraces(ctx, e.UserID)
	if err != nil {
		return err
	}
	for _, id := range left {
		h.hub.LeftChannel(e.UserID, id)
		if members, err := h.st.Channels().MemberIDs(ctx, id); err == nil {
			h.hub.ToUsers(members, map[string]any{"type": "member.left", "channel_id": strconv.FormatInt(id, 10),
				"user_id": strconv.FormatInt(e.UserID, 10)})
		}
	}
	for {
		files, err := p.QueuedFiles(ctx, e.ID, 100)
		if err != nil {
			return err
		}
		if len(files) == 0 {
			break
		}
		for _, f := range files {
			if err := h.files.Delete(ctx, f); err != nil {
				return fmt.Errorf("%w: file %d: %w", errStorage, f.ID, err)
			}
			if err := p.FileGone(ctx, f.ID); err != nil {
				return err
			}
		}
	}
	return p.ErasureFinished(ctx, e.ID, time.Now())
}

// eraseMessages deletes one batch the way Delete does it. Their files are
// queued in the same transaction, so a crash loses no bytes to delete.
func (h *Handler) eraseMessages(ctx context.Context, e model.Erasure, list []model.MessageRef, count bool) error {
	return h.batch(ctx, e.WS, func(tx store.Store, change func(channel, id int64)) error {
		for _, m := range list {
			done, err := tx.Messages().Delete(ctx, m.ID)
			if err != nil {
				return err
			}
			if !done {
				continue
			}
			files, err := tx.Files().FreeForMessage(ctx, m.ID)
			if err == nil {
				err = tx.Privacy().QueueFiles(ctx, e.ID, files)
			}
			if err != nil {
				return err
			}
			change(m.ChannelID, m.ID)
			if m.ParentID != nil {
				change(m.ChannelID, *m.ParentID) // its reply count
			}
		}
		if !count {
			return nil
		}
		return tx.Privacy().ErasureProgress(ctx, e.ID, len(list))
	})
}

// batch runs f in one transaction, records the messages it changed and
// publishes them. Then it leaves the writer free for as long as it held it.
func (h *Handler) batch(ctx context.Context, ws int64, f func(tx store.Store, change func(channel, id int64)) error) error {
	type changed struct{ channel, id, rev int64 }
	var list []changed
	var err error
	start := time.Now()
	h.locked(func() {
		err = h.st.Tx(ctx, func(tx store.Store) error {
			list = list[:0]
			err := f(tx, func(channel, id int64) {
				if !slices.ContainsFunc(list, func(c changed) bool { return c.id == id }) {
					list = append(list, changed{channel: channel, id: id})
				}
			})
			for i := range list {
				if err == nil {
					list[i].rev, err = tx.Messages().RecordChange(ctx, ws, list[i].channel, list[i].id)
				}
			}
			return err
		})
		if err == nil {
			for _, c := range list {
				h.publish(ctx, "message.updated", c.rev, c.id, nil)
			}
		}
	})
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(max(erasePause, time.Since(start))):
		return nil
	}
}

func (h *Handler) dropExports(ctx context.Context) error {
	return h.files.Disk.DropExports(func() ([]string, error) { return h.st.Privacy().DropExports(ctx, time.Now()) })
}

// ExportDue makes the exports people asked for, deletes the expired ones and,
// on the same tick, the reports closed long ago.
func (h *Handler) ExportDue(ctx context.Context) error {
	err := errors.Join(h.dropExports(ctx), h.st.Reports().DropClosed(ctx, time.Now().Add(-reportsFor)))
	due, derr := h.st.Privacy().DueExports(ctx, time.Now())
	if derr != nil {
		return errors.Join(err, derr)
	}
	for _, e := range due {
		if xerr := h.export(ctx, e); xerr != nil && ctx.Err() == nil {
			slog.Error("export not made", "attempt", e.Attempts+1, "err", xerr)
			h.files.Disk.RemoveExport(e.File)
			if e.Attempts+1 >= exportTries {
				xerr = h.st.Privacy().ExportFailed(ctx, e.UserID, e.File, time.Now().Add(exportFor))
			} else {
				xerr = h.st.Privacy().ExportLater(ctx, e.UserID, e.File, time.Now().Add(retryIn(e.Attempts)))
			}
			if xerr != nil && !errors.Is(xerr, store.ErrNotFound) {
				err = errors.Join(err, xerr)
			}
		}
	}
	return err
}

func (h *Handler) export(ctx context.Context, e model.Export) error {
	f, err := h.files.Disk.CreateExport(e.File)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := bufio.NewWriterSize(f, 1<<16)
	z := zip.NewWriter(buf)
	err = h.writeExport(ctx, z, e)
	err = errors.Join(err, z.Close(), buf.Flush(), f.Sync())
	info, serr := f.Stat()
	if err = errors.Join(err, serr); err != nil {
		return err
	}
	if err := h.files.Disk.FinishExport(e.File); err != nil {
		return err
	}
	err = h.st.Privacy().ExportReady(ctx, e.UserID, e.File, info.Size(), time.Now().Add(exportFor))
	if errors.Is(err, store.ErrNotFound) {
		// the account was deleted while this ran: nobody may get the file
		return h.files.Disk.RemoveExport(e.File)
	}
	if err != nil {
		return err
	}
	if err := h.tell(ctx, e.WS, e.UserID, "export "+e.File, "The copy of your data is ready. You can download it in your profile for 24 hours."); err != nil {
		slog.Warn("export not announced", "err", err)
	}
	return nil
}

// writeExport writes the user's own data: never the password's hash, tokens or
// sealed keys, and nothing of channels they cannot read today.
func (h *Handler) writeExport(ctx context.Context, z *zip.Writer, e model.Export) error {
	p := h.st.Privacy()
	put := func(name string, v any, err error) error {
		if err != nil {
			return err
		}
		w, err := z.Create(name)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	u, err := h.st.Users().Get(ctx, e.UserID)
	if err != nil {
		return err
	}
	created, err := p.UserCreated(ctx, e.UserID)
	if err := put("profile.json", map[string]any{"id": strconv.FormatInt(u.ID, 10), "email": u.Email, "display_name": u.DisplayName,
		"nick": u.Nick, "title": u.Title, "role": u.Role, "do_not_disturb": u.DND, "created_at": created}, err); err != nil {
		return err
	}
	sessions, err := p.OwnSessions(ctx, e.UserID)
	if err := put("sessions.json", sessions, err); err != nil {
		return err
	}
	reactions, err := p.OwnReactions(ctx, e.WS, e.UserID)
	if err := put("reactions.json", reactions, err); err != nil {
		return err
	}
	var reminders []model.Reminder
	for _, closed := range []bool{false, true} {
		list, err := h.st.Reminders().List(ctx, e.UserID, closed)
		if err != nil {
			return err
		}
		reminders = append(reminders, list...)
	}
	if err := put("reminders.json", reminders, nil); err != nil {
		return err
	}

	// one message a line, so a long history is never in memory
	w, err := z.Create("messages.jsonl")
	if err != nil {
		return err
	}
	enc, names := json.NewEncoder(w), map[int64]string{}
	err = p.OwnMessages(ctx, e.WS, e.UserID, func(m model.OwnMessage) error {
		name, ok := names[m.ChannelID]
		if !ok {
			a, err := h.st.Channels().Access(ctx, e.WS, m.ChannelID, e.UserID)
			if err != nil {
				return err
			}
			if name = "#" + a.Name; a.Kind == "dm" {
				name = "direct message"
			}
			names[m.ChannelID] = name
		}
		m.Channel = name
		return enc.Encode(m)
	})
	if err != nil {
		return err
	}

	files, err := p.OwnFiles(ctx, e.WS, e.UserID)
	if err != nil {
		return err
	}
	for _, f := range files {
		if !h.files.Disk.Room(f.Size) {
			return errors.New("the disk has no room for the export")
		}
		if err := h.exportFile(ctx, z, f); err != nil {
			return fmt.Errorf("file %d: %w", f.ID, err)
		}
	}
	return nil
}

func (h *Handler) exportFile(ctx context.Context, z *zip.Writer, f model.OwnFile) error {
	st, err := h.files.For(f.WS, f.Storage)
	if err != nil {
		return err
	}
	r, err := st.Open(ctx, f.Key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // deleted since the list was read
	}
	if err != nil {
		return err
	}
	defer r.Close()
	// the id in front keeps names apart; CleanName leaves no path in them
	w, err := z.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("files/%d-%s", f.ID, file.CleanName(f.Name)), Method: zip.Store, Modified: f.CreatedAt})
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return err
}

// tell posts body from budgie into the user's dm with it. The same what posts
// once, also after a crash.
func (h *Handler) tell(ctx context.Context, ws, userID int64, what, body string) error {
	bot, dm, err := h.botDM(ctx, ws, userID)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s %d", what, userID))
	clientID, _ := canonicalUUID(fmt.Sprintf("%x", sum[:16]))
	guard := func(tx store.Store) error {
		u, err := tx.Users().Get(ctx, userID)
		if err == nil && u.Deactivated {
			err = errStale
		}
		return err
	}
	_, _, _, err = h.sendRef(ctx, auth.Session{UserID: bot, WorkspaceID: ws, Role: "member"}, dm, 0, clientID, body, nil, nil, false, 0, guard)
	if errors.Is(err, errStale) {
		return nil
	}
	return err
}

// botDM is the workspace's budgie and the user's dm with it, made the first time.
func (h *Handler) botDM(ctx context.Context, ws, userID int64) (bot, dm int64, err error) {
	b, err := h.st.Users().Bot(ctx, ws)
	if err != nil {
		return 0, 0, err
	}
	key, ids, _ := channel.DMKey(b.ID, []int64{userID}, 2)
	dm, created, err := h.st.Channels().OpenDM(ctx, ws, key, b.ID, ids)
	if err == nil && created {
		// a client that was open before the bot existed does not know it
		h.hub.ToUsers([]int64{userID}, map[string]any{"type": "user.updated", "user": b})
		h.hub.ToUsers([]int64{userID}, map[string]any{"type": "channel.updated", "channel_id": fmt.Sprint(dm)})
	}
	return b.ID, dm, err
}
