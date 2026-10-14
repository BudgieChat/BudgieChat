package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

type messages struct{ *Store }

// msgCols needs "FROM messages m LEFT JOIN threads t ON t.root_id = m.id" (msgFrom).
const msgCols = `m.id, m.channel_id, m.user_id, m.parent_id, m.seq, m.client_id, m.body, m.edited_at,
	m.deleted_at IS NOT NULL, m.created_at, coalesce(t.reply_count, 0), t.last_reply_at,
	coalesce((SELECT json_group_array(json_object('emoji', emoji, 'user_ids', json(ids)) ORDER BY first) FROM
		(SELECT emoji, json_group_array(CAST(user_id AS TEXT) ORDER BY created_at) AS ids, min(created_at) AS first
			FROM reactions WHERE message_id = m.id GROUP BY emoji)), '[]'),
	coalesce((SELECT json_group_array(json_object('id', CAST(id AS TEXT), 'name', name, 'mime', mime, 'size', size) ORDER BY id)
		FROM files WHERE message_id = m.id), '[]')`

const msgFrom = " FROM messages m LEFT JOIN threads t ON t.root_id = m.id "

func scanMessage(r *sql.Rows) (model.Message, error) {
	var m model.Message
	var clientID []byte
	var reactions, files string
	err := r.Scan(&m.ID, &m.ChannelID, &m.UserID, &m.ParentID, &m.Seq, &clientID, &m.Body, &m.EditedAt,
		&m.Deleted, &m.CreatedAt, &m.ReplyCount, &m.LastReplyAt, &reactions, &files)
	m.ClientID = uuidText(clientID)
	m.Reactions, m.Files = []byte(reactions), []byte(files)
	return m, err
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
// means no gaps and no repeats.
func (s messages) InsertTop(ctx context.Context, ws, channelID, userID int64, clientID, body string) (model.Message, error) {
	var id int64
	err := s.atomic(ctx, func(s *Store) error {
		var seq int64
		err := s.wr().QueryRowContext(ctx, "UPDATE channels SET last_seq = last_seq + 1 WHERE id = ? RETURNING last_seq", channelID).Scan(&seq)
		if err != nil {
			return err
		}
		return s.wr().QueryRowContext(ctx, `INSERT INTO messages (workspace_id, channel_id, user_id, seq, client_id, body)
			VALUES (?, ?, ?, ?, ?, ?) RETURNING id`, ws, channelID, userID, seq, uuidBytes(clientID), body).Scan(&id)
	})
	if err != nil {
		return model.Message{}, fail(err)
	}
	return s.Get(ctx, id)
}

func (s messages) InsertReply(ctx context.Context, ws, channelID, rootID, userID int64, clientID, body string) (model.Message, error) {
	var id int64
	err := s.wr().QueryRowContext(ctx, `INSERT INTO messages (workspace_id, channel_id, user_id, parent_id, client_id, body)
		VALUES (?, ?, ?, ?, ?, ?) RETURNING id`, ws, channelID, userID, rootID, uuidBytes(clientID), body).Scan(&id)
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
	_, err := s.wr().ExecContext(ctx, `INSERT OR IGNORE INTO thread_follows (root_id, user_id)
		SELECT ?1, value FROM json_each(?3) UNION SELECT ?1, user_id FROM mentions WHERE message_id = ?2`,
		rootID, replyID, list(users))
	return err
}

func (s messages) FollowAndRead(ctx context.Context, rootID, userID, replyID int64) error {
	_, err := s.wr().ExecContext(ctx, `INSERT INTO thread_follows (root_id, user_id, last_read_id) VALUES (?, ?, ?)
		ON CONFLICT (root_id, user_id) DO UPDATE SET last_read_id = max(last_read_id, excluded.last_read_id)`,
		rootID, userID, replyID)
	return err
}

// BumpThread keeps the biggest reply: with one writer at a time they come in
// order anyway, but a backfill may not.
func (s messages) BumpThread(ctx context.Context, reply model.Message) error {
	_, err := s.wr().ExecContext(ctx, `INSERT INTO threads (root_id, channel_id, reply_count, last_reply_id, last_reply_at)
		VALUES (?, ?, 1, ?, ?)
		ON CONFLICT (root_id) DO UPDATE SET reply_count = reply_count + 1,
			last_reply_id = max(last_reply_id, excluded.last_reply_id),
			last_reply_at = max(last_reply_at, excluded.last_reply_at)`,
		*reply.ParentID, reply.ChannelID, reply.ID, reply.CreatedAt)
	return err
}

func (s messages) RecordChange(ctx context.Context, ws, channelID int64, ids ...int64) (int64, error) {
	revs, err := query(ctx, s.wr(), scanInt, `INSERT INTO changes (workspace_id, channel_id, message_id)
		SELECT ?, ?, value FROM json_each(?) RETURNING rev`, ws, channelID, list(ids))
	if err != nil || len(revs) == 0 {
		return 0, err
	}
	return slices.Max(revs), nil
}

func (s messages) Edit(ctx context.Context, id int64, body string) (model.Message, error) {
	err := one(s.wr().ExecContext(ctx, "UPDATE messages SET body = ?, edited_at = ? WHERE id = ? AND deleted_at IS NULL",
		body, time.Now(), id))
	if err != nil {
		return model.Message{}, err
	}
	return s.Get(ctx, id)
}

func (s messages) Delete(ctx context.Context, id int64) (bool, error) {
	var done bool
	err := s.atomic(ctx, func(s *Store) error {
		var err error
		done, err = changed(s.wr().ExecContext(ctx, "UPDATE messages SET deleted_at = ?, body = '' WHERE id = ? AND deleted_at IS NULL",
			time.Now(), id))
		if err != nil || !done {
			return err
		}
		for _, q := range []string{
			"DELETE FROM mentions WHERE message_id = ?",
			"DELETE FROM reactions WHERE message_id = ?",
			"DELETE FROM notify_jobs WHERE last_message_id = ?",
		} {
			if _, err := s.wr().ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	})
	return done, err
}

func (s messages) React(ctx context.Context, id, userID int64, emoji string) (bool, error) {
	return changed(s.wr().ExecContext(ctx, "INSERT INTO reactions (message_id, user_id, emoji) VALUES (?, ?, ?) ON CONFLICT DO NOTHING",
		id, userID, emoji))
}

func (s messages) Unreact(ctx context.Context, id, userID int64, emoji string) (bool, error) {
	return changed(s.wr().ExecContext(ctx, "DELETE FROM reactions WHERE message_id = ? AND user_id = ? AND emoji = ?",
		id, userID, emoji))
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
			SET last_read_id = max(last_read_id, min(?3, (SELECT last_reply_id FROM threads WHERE root_id = ?1)))
			WHERE root_id = ?1 AND user_id = ?2 AND EXISTS (SELECT 1 FROM threads WHERE root_id = ?1)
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
	err := s.rd().QueryRowContext(ctx, "SELECT min(rev), max(rev) FROM changes WHERE workspace_id = ?", ws).Scan(&oldest, &newest)
	return oldest, newest, err
}

// Changes: a message changed many times comes once, with its last rev; paging on
// that rev still shows every message, because its last change sorts after the others.
func (s messages) Changes(ctx context.Context, ws, since, userID int64, limit int) ([]model.Change, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.Change, error) {
		var c model.Change
		m := &c.Message
		var clientID []byte
		var reactions, files string
		err := r.Scan(&c.Rev, &m.ID, &m.ChannelID, &m.UserID, &m.ParentID, &m.Seq, &clientID, &m.Body, &m.EditedAt,
			&m.Deleted, &m.CreatedAt, &m.ReplyCount, &m.LastReplyAt, &reactions, &files)
		m.ClientID = uuidText(clientID)
		m.Reactions, m.Files = []byte(reactions), []byte(files)
		return c, err
	}, `SELECT c.rev, `+msgCols+` FROM (
			SELECT message_id, max(rev) AS rev FROM changes
			WHERE workspace_id = ?1 AND rev > ?2
			AND channel_id IN (SELECT channel_id FROM channel_members WHERE user_id = ?3)
			GROUP BY message_id ORDER BY 2 LIMIT ?4
		) c JOIN messages m ON m.id = c.message_id LEFT JOIN threads t ON t.root_id = m.id ORDER BY c.rev`,
		ws, since, userID, limit)
}

func (s messages) PruneChanges(ctx context.Context, ws int64, before time.Time) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM changes WHERE workspace_id = ? AND created_at < ?", ws, before)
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
