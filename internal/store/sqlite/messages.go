package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

type messages struct{ *Store }

// msgCols needs "FROM messages m LEFT JOIN threads t ON t.root_id = m.id" (msgFrom).
const msgCols = `m.id, m.channel_id, m.user_id, m.parent_id, m.seq, m.client_id, m.body, m.edited_at,
	m.deleted_at IS NOT NULL, m.created_at, coalesce(t.reply_count, 0), t.last_reply_at,
	coalesce((SELECT json_group_array(json_object('emoji', emoji, 'user_ids', json(ids)) ORDER BY first) FROM
		(SELECT emoji, json_group_array(CAST(user_id AS TEXT) ORDER BY created_at) AS ids, min(created_at) AS first
			FROM reactions WHERE message_id = m.id GROUP BY emoji)), '[]'),
	coalesce((SELECT json_group_array(json_object('id', CAST(id AS TEXT), 'name', name, 'mime', mime, 'size', size) ORDER BY id)
		FROM files WHERE message_id = m.id), '[]'),
	CASE WHEN m.e2e IS NOT NULL THEN json_set(m.e2e, '$.keys', json((SELECT json_group_array(json_object(
		'user_id', CAST(k.user_id AS TEXT), 'kid', CAST(k.kid AS TEXT), 'enc', k.enc) ORDER BY k.user_id, k.kid)
		FROM message_keys k WHERE k.message_id = m.id))) END, m.ref_id, m.call,
	(SELECT pinned_by FROM pinned_messages WHERE message_id = m.id)`

const msgFrom = " FROM messages m LEFT JOIN threads t ON t.root_id = m.id "

func scanMessage(r *sql.Rows) (model.Message, error) {
	var m model.Message
	err := scanInto(r, &m)
	return m, err
}

// scanInto reads msgCols into m, after the columns of before.
func scanInto(r *sql.Rows, m *model.Message, before ...any) error {
	var clientID []byte
	var reactions, files string
	var e2e, call *string
	err := r.Scan(append(before, &m.ID, &m.ChannelID, &m.UserID, &m.ParentID, &m.Seq, &clientID, &m.Body, &m.EditedAt,
		&m.Deleted, &m.CreatedAt, &m.ReplyCount, &m.LastReplyAt, &reactions, &files, &e2e, &m.RefID, &call, &m.PinnedBy)...)
	m.ClientID = uuidText(clientID)
	m.Reactions, m.Files = []byte(reactions), []byte(files)
	if e2e != nil {
		m.E2E = []byte(*e2e)
	}
	if call != nil {
		m.Call = []byte(*call)
	}
	return err
}

func (s messages) one(ctx context.Context, where string, args ...any) (model.Message, error) {
	list, err := query(ctx, s.rd(), scanMessage, "SELECT "+msgCols+msgFrom+"WHERE "+where, args...)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return model.Message{}, fail(err)
	}
	return list[0], nil
}

func (s messages) Get(ctx context.Context, id int64) (model.Message, error) {
	return s.one(ctx, "m.id = ?", id)
}

func (s messages) ByClientID(ctx context.Context, userID int64, clientID string) (model.Message, error) {
	return s.one(ctx, "m.user_id = ? AND m.client_id = ?", userID, uuidBytes(clientID))
}

func (s messages) SetRef(ctx context.Context, id, ref int64) error {
	return one(s.wr().ExecContext(ctx, "UPDATE messages SET ref_id = ? WHERE id = ?", ref, id))
}

// "parent_id IS NULL" is needed to use the (channel_id, seq) partial index.
func (s messages) Page(ctx context.Context, channelID, beforeSeq int64, limit int) ([]model.Message, error) {
	return query(ctx, s.rd(), scanMessage, "SELECT "+msgCols+msgFrom+
		"WHERE m.channel_id = ? AND m.parent_id IS NULL AND m.seq < ? ORDER BY m.seq DESC LIMIT ?", channelID, beforeSeq, limit)
}

func (s messages) SeqOf(ctx context.Context, id, channelID int64) (int64, error) {
	var seq int64
	err := s.rd().QueryRowContext(ctx, "SELECT seq FROM messages WHERE id = ? AND channel_id = ? AND parent_id IS NULL",
		id, channelID).Scan(&seq)
	return seq, fail(err)
}

func (s messages) Replies(ctx context.Context, rootID, afterID int64, limit int) ([]model.Message, error) {
	return query(ctx, s.rd(), scanMessage, "SELECT "+msgCols+msgFrom+
		"WHERE m.parent_id = ? AND m.id > ? ORDER BY m.id LIMIT ?", rootID, afterID, limit)
}

// InsertTop takes the next seq inside the transaction; one writer at a time
// means no gaps and no repeats. The writer has read the channel up to it.
// ponytail: the writer's own pending pushes for the channel are left to the worker's read check
func (s messages) InsertTop(ctx context.Context, ws, channelID, userID int64, clientID, body string) (model.Message, error) {
	var id int64
	err := s.atomic(ctx, func(s *Store) error {
		var seq int64
		err := s.wr().QueryRowContext(ctx, "UPDATE channels SET last_seq = last_seq + 1 WHERE id = ? RETURNING last_seq", channelID).Scan(&seq)
		if err != nil {
			return err
		}
		if _, err := s.wr().ExecContext(ctx, "UPDATE channel_members SET last_read_seq = ?3 WHERE channel_id = ?1 AND user_id = ?2",
			channelID, userID, seq); err != nil {
			return err
		}
		return s.wr().QueryRowContext(ctx, `INSERT INTO messages (id, workspace_id, channel_id, user_id, seq, client_id, body)
			VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`, s.newID(), ws, channelID, userID, seq, uuidBytes(clientID), body).Scan(&id)
	})
	if err != nil {
		return model.Message{}, fail(err)
	}
	return s.Get(ctx, id)
}

// InsertCall writes a call's line. It takes the next seq like InsertTop, but whoever
// had read everything still has, the writer no more than others. An unread line
// (started, or missed) stays unread for everyone but the writer.
func (s messages) InsertCall(ctx context.Context, ws, channelID, userID int64, call string, unread bool) (model.Message, error) {
	var id int64
	err := s.atomic(ctx, func(s *Store) error {
		var seq int64
		err := s.wr().QueryRowContext(ctx, "UPDATE channels SET last_seq = last_seq + 1 WHERE id = ? RETURNING last_seq", channelID).Scan(&seq)
		if err != nil {
			return err
		}
		if _, err := s.wr().ExecContext(ctx, `UPDATE channel_members SET last_read_seq = ?2
			WHERE channel_id = ?1 AND last_read_seq = ?2 - 1 AND (NOT ?3 OR user_id = ?4)`,
			channelID, seq, unread, userID); err != nil {
			return err
		}
		return s.wr().QueryRowContext(ctx, `INSERT INTO messages (id, workspace_id, channel_id, user_id, seq, client_id, body, call)
			VALUES (?, ?, ?, ?, ?, randomblob(16), '', ?) RETURNING id`, s.newID(), ws, channelID, userID, seq, call).Scan(&id)
	})
	if err != nil {
		return model.Message{}, fail(err)
	}
	return s.Get(ctx, id)
}

func (s messages) InsertReply(ctx context.Context, ws, channelID, rootID, userID int64, clientID, body string) (model.Message, error) {
	var id int64
	err := s.atomic(ctx, func(s *Store) error {
		return s.wr().QueryRowContext(ctx, `INSERT INTO messages (id, workspace_id, channel_id, user_id, parent_id, client_id, body)
			VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`, s.newID(), ws, channelID, userID, rootID, uuidBytes(clientID), body).Scan(&id)
	})
	if err != nil {
		return model.Message{}, fail(err)
	}
	return s.Get(ctx, id)
}

func (s messages) AddMentions(ctx context.Context, m model.Message, users []int64, everyone bool) error {
	if len(users) == 0 && !everyone {
		return nil
	}
	_, err := s.wr().ExecContext(ctx, `INSERT INTO mentions (message_id, user_id, channel_id, seq, root_id)
		SELECT ?1, user_id, ?2, ?3, ?4 FROM channel_members
		WHERE channel_id = ?2 AND user_id <> ?5 AND (?6 OR user_id IN (SELECT value FROM json_each(?7)))`,
		m.ID, m.ChannelID, m.Seq, m.ParentID, m.UserID, everyone, list(users))
	return err
}

func (s messages) ClearMentions(ctx context.Context, id int64) ([]int64, error) {
	return query(ctx, s.wr(), scanInt, "DELETE FROM mentions WHERE message_id = ? RETURNING user_id", id)
}

func (s messages) Mentioned(ctx context.Context, id int64) ([]int64, error) {
	return query(ctx, s.rd(), scanInt, "SELECT user_id FROM mentions WHERE message_id = ? ORDER BY user_id", id)
}

func (s messages) Follow(ctx context.Context, rootID, replyID int64, users []int64) error {
	// a new follower has not read the reply that made them follow
	// only members of the channel follow: a removed root author does not come back
	_, err := s.wr().ExecContext(ctx, `INSERT OR IGNORE INTO thread_follows (root_id, user_id, unread)
		SELECT ?1, value, 1 FROM json_each(?3) WHERE value IN (SELECT user_id FROM channel_members
			WHERE channel_id = (SELECT channel_id FROM messages WHERE id = ?1))
		UNION SELECT ?1, user_id, 1 FROM mentions WHERE message_id = ?2`,
		rootID, replyID, list(users))
	return err
}

func (s messages) FollowAndRead(ctx context.Context, rootID, userID, replyID int64) error {
	_, err := s.wr().ExecContext(ctx, `INSERT INTO thread_follows (root_id, user_id, last_read_id, unread)
		VALUES (?1, ?2, ?3, ?3 < coalesce((SELECT last_reply_id FROM threads WHERE root_id = ?1), 0))
		ON CONFLICT (root_id, user_id) DO UPDATE SET last_read_id = max(last_read_id, excluded.last_read_id),
			unread = max(last_read_id, excluded.last_read_id) < coalesce((SELECT last_reply_id FROM threads WHERE root_id = ?1), 0)`,
		rootID, userID, replyID)
	return err
}

// BumpThread keeps the biggest reply, whatever order the replies come in.
func (s messages) BumpThread(ctx context.Context, reply model.Message) error {
	_, err := s.wr().ExecContext(ctx, `INSERT INTO threads (root_id, channel_id, reply_count, last_reply_id, last_reply_at)
		VALUES (?, ?, 1, ?, ?)
		ON CONFLICT (root_id) DO UPDATE SET reply_count = reply_count + 1,
			last_reply_id = max(last_reply_id, excluded.last_reply_id),
			last_reply_at = max(last_reply_at, excluded.last_reply_at)`,
		*reply.ParentID, reply.ChannelID, reply.ID, reply.CreatedAt)
	if err != nil {
		return err
	}
	// followers who have not read this far get the thread back as unread
	_, err = s.wr().ExecContext(ctx, `UPDATE thread_follows SET unread = 1
		WHERE root_id = ? AND last_read_id < ? AND NOT unread`, *reply.ParentID, reply.ID)
	return err
}

// RecordChange takes len(ids) revs from the workspace's counter, one per id in order.
func (s messages) RecordChange(ctx context.Context, ws, channelID int64, ids ...int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var rev int64
	err := s.atomic(ctx, func(s *Store) error {
		err := s.wr().QueryRowContext(ctx, "UPDATE workspaces SET last_rev = last_rev + ? WHERE id = ? RETURNING last_rev",
			len(ids), ws).Scan(&rev)
		if err != nil {
			return fail(err)
		}
		_, err = s.wr().ExecContext(ctx, `INSERT INTO changes (workspace_id, rev, channel_id, message_id)
			SELECT ?1, ?2 + key, ?3, value FROM json_each(?4)`, ws, rev-int64(len(ids))+1, channelID, list(ids))
		return err
	})
	if err != nil {
		return 0, err
	}
	return rev, nil
}

func (s messages) Edit(ctx context.Context, id int64, body string) (model.Message, error) {
	err := one(s.wr().ExecContext(ctx, "UPDATE messages SET body = ?, edited_at = ? WHERE id = ? AND deleted_at IS NULL",
		body, time.Now(), id))
	if err != nil {
		return model.Message{}, err
	}
	return s.Get(ctx, id)
}

func (s messages) SetE2E(ctx context.Context, id int64, env string, keys []model.MessageKey) error {
	return s.atomic(ctx, func(s *Store) error {
		var channelID, sender int64
		if err := s.wr().QueryRowContext(ctx, "UPDATE messages SET e2e = ? WHERE id = ? RETURNING channel_id, user_id", env, id).
			Scan(&channelID, &sender); err != nil {
			return fail(err)
		}
		// copies given back sealed the old key: they open nothing after an edit
		if _, err := s.wr().ExecContext(ctx, "DELETE FROM message_keys WHERE message_id = ?", id); err != nil {
			return err
		}
		for _, k := range keys {
			if _, err := s.wr().ExecContext(ctx, `INSERT INTO message_keys (message_id, user_id, kid, given_by, enc)
				VALUES (?, ?, ?, ?, ?)`, id, k.UserID, k.Kid, sender, k.Enc); err != nil {
				return err
			}
		}
		_, err := s.wr().ExecContext(ctx, "UPDATE channels SET encrypted = 1 WHERE id = ? AND NOT encrypted", channelID)
		return err
	})
}

func (s messages) Delete(ctx context.Context, id int64) (bool, error) {
	var done bool
	err := s.atomic(ctx, func(s *Store) error {
		var channelID int64
		var parentID *int64
		err := s.wr().QueryRowContext(ctx, `UPDATE messages SET deleted_at = ?, body = '', e2e = NULL WHERE id = ? AND deleted_at IS NULL
			RETURNING channel_id, parent_id`, time.Now(), id).Scan(&channelID, &parentID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		done = true
		for _, q := range []string{"DELETE FROM mentions WHERE message_id = ?", "DELETE FROM reactions WHERE message_id = ?",
			"DELETE FROM message_keys WHERE message_id = ?", "DELETE FROM pinned_messages WHERE message_id = ?"} {
			if _, err := s.wr().ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		if parentID != nil {
			// the thread counts live replies; with none left it is gone
			for _, q := range []string{
				`UPDATE threads SET reply_count = reply_count - 1,
					last_reply_id = coalesce(l.id, last_reply_id), last_reply_at = coalesce(l.created_at, last_reply_at)
					FROM (SELECT max(id) AS id, created_at FROM messages WHERE parent_id = ?1 AND deleted_at IS NULL) l
					WHERE root_id = ?1`,
				"DELETE FROM threads WHERE root_id = ?1 AND reply_count <= 0",
				`UPDATE thread_follows SET unread = last_read_id < coalesce((SELECT last_reply_id FROM threads WHERE root_id = ?1), 0)
					WHERE root_id = ?1 AND unread`,
			} {
				if _, err := s.wr().ExecContext(ctx, q, *parentID); err != nil {
					return err
				}
			}
		}
		// a job that counted more messages moves to the one before in the same
		// channel or thread, if that one would notify the job's user too: not
		// their own, and for a mentions level channel one that mentions them.
		// Otherwise the job ends. Only the last 100 are looked at, through the
		// (channel_id, seq) or (parent_id, id) index: a whole channel scan under
		// the writer took 80 ms at 300k messages. A call's line notifies when started or missed.
		recent := `SELECT id, user_id FROM messages WHERE channel_id = ?2 AND parent_id IS NULL AND deleted_at IS NULL
			AND (call IS NULL OR json_extract(call, '$.missed') OR json_extract(call, '$.event') = 'started')
			AND seq < (SELECT seq FROM messages WHERE id = ?1) ORDER BY seq DESC LIMIT 100`
		if parentID != nil {
			recent = `SELECT id, user_id FROM messages WHERE parent_id = ?3 AND id < ?1 AND deleted_at IS NULL
				ORDER BY id DESC LIMIT 100`
		}
		if _, err := s.wr().ExecContext(ctx, `WITH recent AS (`+recent+`)
			UPDATE notify_jobs SET last_message_id = p.prev, msg_count = msg_count - 1
			FROM (SELECT j.user_id AS u, (SELECT max(r.id) FROM recent r WHERE r.user_id <> j.user_id
					AND (?3 IS NOT NULL OR c.kind = 'dm' OR cm.notify_level = 'all'
						OR EXISTS (SELECT 1 FROM mentions mn WHERE mn.message_id = r.id AND mn.user_id = j.user_id))) AS prev
				FROM notify_jobs j JOIN channels c ON c.id = j.channel_id
				LEFT JOIN channel_members cm ON cm.channel_id = j.channel_id AND cm.user_id = j.user_id
				WHERE j.last_message_id = ?1 AND j.msg_count > 1) p
			WHERE notify_jobs.last_message_id = ?1 AND notify_jobs.user_id = p.u AND p.prev IS NOT NULL`,
			id, channelID, parentID); err != nil {
			return err
		}
		_, err = s.wr().ExecContext(ctx, "DELETE FROM notify_jobs WHERE last_message_id = ?", id)
		return err
	})
	return done, err
}

// React keeps created_at rising within a message: reactions sort by it, and two
// in the same millisecond would otherwise fall back to the order of the emoji bytes.
func (s messages) React(ctx context.Context, id, userID int64, emoji string) (bool, error) {
	var done bool
	err := s.atomic(ctx, func(s *Store) error {
		var own, emojis int
		var mine, there bool
		err := s.rd().QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM reactions WHERE message_id = ?1 AND user_id = ?2),
			(SELECT count(DISTINCT emoji) FROM reactions WHERE message_id = ?1),
			EXISTS (SELECT 1 FROM reactions WHERE message_id = ?1 AND user_id = ?2 AND emoji = ?3),
			EXISTS (SELECT 1 FROM reactions WHERE message_id = ?1 AND emoji = ?3)`,
			id, userID, emoji).Scan(&own, &emojis, &mine, &there)
		switch {
		case err != nil:
			return err
		case mine:
			return nil
		// joining an emoji that is there passes the message limit
		case own >= store.MaxOwnReactions || !there && emojis >= store.MaxEmojis:
			return store.ErrQuota
		}
		done, err = changed(s.wr().ExecContext(ctx, `INSERT INTO reactions (message_id, user_id, emoji, created_at)
			VALUES (?1, ?2, ?3, max(CAST(unixepoch('subsec') * 1000 AS INTEGER),
				coalesce((SELECT max(created_at) + 1 FROM reactions WHERE message_id = ?1), 0)))
			ON CONFLICT DO NOTHING`, id, userID, emoji))
		return err
	})
	return done, err
}

func (s messages) Unreact(ctx context.Context, id, userID int64, emoji string) (bool, error) {
	return changed(s.wr().ExecContext(ctx, "DELETE FROM reactions WHERE message_id = ? AND user_id = ? AND emoji = ?",
		id, userID, emoji))
}

func (s messages) Pin(ctx context.Context, id, userID int64) (bool, error) {
	var done bool
	err := s.atomic(ctx, func(s *Store) error {
		var pins int
		var there bool
		err := s.rd().QueryRowContext(ctx, `SELECT count(*), coalesce(max(message_id = ?1), 0) FROM pinned_messages
			WHERE channel_id = (SELECT channel_id FROM messages WHERE id = ?1)`, id).Scan(&pins, &there)
		switch {
		case err != nil:
			return err
		case there:
			return nil
		case pins >= store.MaxPins:
			return store.ErrQuota
		}
		done, err = changed(s.wr().ExecContext(ctx, `INSERT INTO pinned_messages (message_id, channel_id, pinned_by)
			SELECT id, channel_id, ? FROM messages WHERE id = ?`, userID, id))
		return err
	})
	return done, err
}

func (s messages) Unpin(ctx context.Context, id int64) (bool, error) {
	return changed(s.wr().ExecContext(ctx, "DELETE FROM pinned_messages WHERE message_id = ?", id))
}

func (s messages) Pinned(ctx context.Context, channelID int64) ([]model.Message, error) {
	return query(ctx, s.rd(), scanMessage, "SELECT "+msgCols+msgFrom+
		"JOIN pinned_messages p ON p.message_id = m.id WHERE p.channel_id = ? ORDER BY p.pinned_at DESC, m.id DESC", channelID)
}

// closeJobs deletes the push jobs a read covers and reports if one was pushed.
func closeJobs(ctx context.Context, s *Store, sqlText string, args ...any) (bool, error) {
	states, err := query(ctx, s.wr(), scanString, sqlText, args...)
	return slices.Contains(states, "pushed"), err
}

func (s messages) ReadChannel(ctx context.Context, channelID, userID, seq int64) (int64, bool, error) {
	var cursor int64
	var pushed bool
	err := s.atomic(ctx, func(s *Store) error {
		err := s.wr().QueryRowContext(ctx, `UPDATE channel_members
			SET last_read_seq = max(last_read_seq, min(?3, (SELECT last_seq FROM channels WHERE id = ?1)))
			WHERE channel_id = ?1 AND user_id = ?2 RETURNING last_read_seq`, channelID, userID, seq).Scan(&cursor)
		if err != nil {
			return fail(err)
		}
		pushed, err = closeJobs(ctx, s, `DELETE FROM notify_jobs WHERE user_id = ?1 AND channel_id = ?2 AND root_id = 0
			AND EXISTS (SELECT 1 FROM messages msg WHERE msg.id = notify_jobs.last_message_id AND msg.seq <= ?3)
			RETURNING state`,
			userID, channelID, cursor)
		return err
	})
	return cursor, pushed, err
}

func (s messages) ReadThread(ctx context.Context, rootID, userID, messageID int64) (int64, bool, error) {
	var cursor int64
	var pushed bool
	err := s.atomic(ctx, func(s *Store) error {
		err := s.wr().QueryRowContext(ctx, `UPDATE thread_follows
			SET last_read_id = max(last_read_id, min(?3, (SELECT last_reply_id FROM threads WHERE root_id = ?1))),
				unread = max(last_read_id, min(?3, (SELECT last_reply_id FROM threads WHERE root_id = ?1)))
					< (SELECT last_reply_id FROM threads WHERE root_id = ?1)
			WHERE root_id = ?1 AND user_id = ?2 AND EXISTS (SELECT 1 FROM threads WHERE root_id = ?1)
			-- a follow row left over gives someone who left nothing
			AND EXISTS (SELECT 1 FROM channel_members WHERE user_id = ?2
				AND channel_id = (SELECT channel_id FROM messages WHERE id = ?1))
			RETURNING last_read_id`, rootID, userID, messageID).Scan(&cursor)
		if err != nil {
			return fail(err)
		}
		pushed, err = closeJobs(ctx, s, `DELETE FROM notify_jobs WHERE user_id = ? AND root_id = ? AND last_message_id <= ?
			RETURNING state`, userID, rootID, cursor)
		return err
	})
	return cursor, pushed, err
}

func (s messages) ChangeRange(ctx context.Context, ws int64) (*int64, *int64, error) {
	var oldest, newest *int64
	// two subqueries: min and max in one select scan the whole index, each alone reads one end
	err := s.rd().QueryRowContext(ctx, `SELECT (SELECT min(rev) FROM changes WHERE workspace_id = ?1),
		(SELECT max(rev) FROM changes WHERE workspace_id = ?1)`, ws).Scan(&oldest, &newest)
	return oldest, newest, err
}

// Changes: a message changed many times comes once, with its last rev; paging on
// that rev still shows every message, because its last change sorts after the others.
// "No later change of the same message" walks the (message_id, rev) index per
// row; grouping the whole tail of the log took 250 ms a page at 400k changes.
func (s messages) Changes(ctx context.Context, ws, since, userID int64, limit int) ([]model.Change, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.Change, error) {
		var c model.Change
		err := scanInto(r, &c.Message, &c.Rev)
		return c, err
	}, `SELECT c.rev, `+msgCols+` FROM (
			SELECT c.message_id, c.rev FROM channel_members cm CROSS JOIN changes c -- CROSS keeps memberships first, the planner may not reorder
			ON c.rev IN (
				-- at most limit per channel: the log of other channels is never read
				SELECT x.rev FROM changes x WHERE x.channel_id = cm.channel_id AND x.rev > ?2
				AND NOT EXISTS (SELECT 1 FROM changes l WHERE l.message_id = x.message_id AND l.rev > x.rev)
				ORDER BY x.rev LIMIT ?4)
			WHERE cm.user_id = ?3 AND c.workspace_id = ?1
			ORDER BY c.rev LIMIT ?4
		) c JOIN messages m ON m.id = c.message_id LEFT JOIN threads t ON t.root_id = m.id ORDER BY c.rev`,
		ws, since, userID, limit)
}

// pruneChanges deletes up to the first change to keep. created_at has no index,
// but it grows with rev, so the walk stops at the cutoff instead of reading the whole log.
const pruneChanges = `DELETE FROM changes WHERE workspace_id = ?1 AND rev < coalesce(
	(SELECT rev FROM changes WHERE workspace_id = ?1 AND created_at >= ?2 ORDER BY rev LIMIT 1), 9223372036854775807)`

func (s messages) PruneChanges(ctx context.Context, ws int64, before time.Time) error {
	_, err := s.wr().ExecContext(ctx, pruneChanges, ws, before)
	return err
}

// Search: every word must be in the message. Words of two letters and more
// match as prefixes ("deploy fri" finds "deployed on Friday"); a one letter
// prefix would merge the lists of a huge share of all words.
func (s messages) Search(ctx context.Context, userID int64, words []string, beforeID int64, limit int) ([]model.Message, error) {
	terms := make([]string, len(words))
	for i, w := range words {
		// quoted, so the text can never be fts syntax
		terms[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
		if len([]rune(w)) >= 2 {
			terms[i] += "*"
		}
	}
	return query(ctx, s.rd(), scanMessage, "SELECT "+msgCols+` FROM messages_fts
		JOIN messages m ON m.id = messages_fts.rowid LEFT JOIN threads t ON t.root_id = m.id
		WHERE messages_fts MATCH ? AND messages_fts.rowid < ?
		AND m.channel_id IN (SELECT channel_id FROM channel_members WHERE user_id = ?)
		ORDER BY messages_fts.rowid DESC LIMIT ?`, strings.Join(terms, " AND "), beforeID, userID, limit)
}
