package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

type channels struct{ *Store }

// The counts read mentions by their copied channel_id and seq, without joining
// messages. thread_unread groups the user's unread follows once for all channels:
// a subquery per channel would read them all again for each one. Threads quiet
// for 30 days are not counted, for thread_mention_count either. ?1 is the user.
const memberCols = `c.id, c.kind, c.name, c.dm_key, c.last_seq, m.last_read_seq, m.notify_level, m.muted, c.archived_at IS NOT NULL, c.encrypted, c.created_by,
	(SELECT count(*) FROM mentions mn
		WHERE mn.user_id = m.user_id AND mn.channel_id = c.id AND mn.seq IS NOT NULL AND mn.seq > m.last_read_seq),
	coalesce(tu.n, 0),
	(SELECT count(*) FROM mentions mn JOIN thread_follows f ON f.root_id = mn.root_id AND f.user_id = mn.user_id
		JOIN threads t ON t.root_id = mn.root_id
		WHERE mn.user_id = m.user_id AND mn.channel_id = c.id AND mn.root_id IS NOT NULL AND mn.message_id > f.last_read_id
		AND t.last_reply_at > CAST(unixepoch('now', '-30 days') * 1000 AS INTEGER))
	FROM channels c JOIN channel_members m ON m.channel_id = c.id
	LEFT JOIN (SELECT t.channel_id, count(*) AS n FROM thread_follows f JOIN threads t ON t.root_id = f.root_id
		WHERE f.user_id = ?1 AND f.unread = 1 AND t.last_reply_at > CAST(unixepoch('now', '-30 days') * 1000 AS INTEGER)
		GROUP BY t.channel_id) tu ON tu.channel_id = c.id`

func scanChannel(r *sql.Rows) (model.Channel, error) {
	var c model.Channel
	var dmKey *string
	err := r.Scan(&c.ID, &c.Kind, &c.Name, &dmKey, &c.LastSeq, &c.LastReadSeq, &c.NotifyLevel, &c.Muted, &c.Archived,
		&c.Encrypted, &c.CreatedBy, &c.Mentions, &c.ThreadUnread, &c.ThreadMentions)
	if dmKey != nil {
		c.MemberIDs = strings.Split(*dmKey, ":")
	}
	return c, err
}

func (s channels) List(ctx context.Context, userID int64) ([]model.Channel, error) {
	return query(ctx, s.rd(), scanChannel, "SELECT "+memberCols+" WHERE m.user_id = ?1 ORDER BY c.id", userID)
}

func (s channels) Get(ctx context.Context, userID, channelID int64) (model.Channel, error) {
	list, err := query(ctx, s.rd(), scanChannel, "SELECT "+memberCols+" WHERE m.user_id = ?1 AND c.id = ?2", userID, channelID)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return model.Channel{}, fail(err)
	}
	return list[0], nil
}

func (s channels) Public(ctx context.Context, ws, userID int64) ([]model.PublicChannel, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.PublicChannel, error) {
		var p model.PublicChannel
		return p, r.Scan(&p.ID, &p.Name, &p.Joined)
	}, `SELECT c.id, c.name,
		EXISTS (SELECT 1 FROM channel_members m WHERE m.channel_id = c.id AND m.user_id = ?2)
		FROM channels c WHERE c.workspace_id = ?1 AND c.kind = 'public' AND c.archived_at IS NULL
		ORDER BY lower(c.name)`, ws, userID)
}

func (s channels) Create(ctx context.Context, ws int64, kind, name string, by int64) (int64, error) {
	var id int64
	err := s.atomic(ctx, func(s *Store) error {
		// a public name shows to everyone, so nobody takes it; private names never clash
		return s.wr().QueryRowContext(ctx, `INSERT INTO channels (id, workspace_id, kind, name, created_by)
			SELECT ?5, ?1, ?2, ?3, ?4 WHERE NOT EXISTS (SELECT 1 FROM channels
				WHERE workspace_id = ?1 AND kind = 'public' AND lower(name) = lower(?3))
			RETURNING id`, ws, kind, name, by, s.newID()).Scan(&id)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, store.ErrConflict
	}
	return id, fail(err)
}

func (s channels) AddMember(ctx context.Context, channelID, userID int64, notifyLevel string) error {
	_, err := s.wr().ExecContext(ctx, `INSERT INTO channel_members (channel_id, user_id, last_read_seq, notify_level)
		SELECT id, ?2, last_seq, ?3 FROM channels WHERE id = ?1
		ON CONFLICT DO NOTHING`, channelID, userID, notifyLevel)
	return err
}

func (s channels) RemoveMember(ctx context.Context, channelID, userID int64) error {
	return s.atomic(ctx, func(s *Store) error {
		for _, q := range []string{
			"DELETE FROM channel_members WHERE channel_id = ?1 AND user_id = ?2",
			"DELETE FROM notify_jobs WHERE channel_id = ?1 AND user_id = ?2",
			// walks the user's follows, not the channel's messages
			"DELETE FROM thread_follows WHERE user_id = ?2 AND (SELECT channel_id FROM messages WHERE id = root_id) = ?1",
		} {
			if _, err := s.wr().ExecContext(ctx, q, channelID, userID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s channels) CreateGeneral(ctx context.Context, ws, adminID int64) error {
	return s.atomic(ctx, func(s *Store) error {
		id, err := s.Channels().Create(ctx, ws, "public", "general", adminID)
		if err != nil {
			return err
		}
		return s.Channels().AddMember(ctx, id, adminID, "mentions")
	})
}

// JoinGeneral finds #general by name.
// ponytail: nobody can rename or delete channels yet
func (s channels) JoinGeneral(ctx context.Context, ws, userID int64) error {
	var id int64
	err := s.rd().QueryRowContext(ctx, "SELECT id FROM channels WHERE workspace_id = ? AND kind = 'public' AND lower(name) = 'general'", ws).Scan(&id)
	if err != nil {
		return fail(err)
	}
	return s.AddMember(ctx, id, userID, "mentions")
}

func (s channels) MemberIDs(ctx context.Context, channelID int64) ([]int64, error) {
	return query(ctx, s.rd(), scanInt, "SELECT user_id FROM channel_members WHERE channel_id = ?", channelID)
}

func (s channels) Access(ctx context.Context, ws, channelID, userID int64) (model.ChannelAccess, error) {
	var a model.ChannelAccess
	err := s.rd().QueryRowContext(ctx, `SELECT c.kind, c.created_by,
		EXISTS (SELECT 1 FROM channel_members m WHERE m.channel_id = c.id AND m.user_id = ?3), c.encrypted, coalesce(c.name, ''),
		c.archived_at IS NOT NULL
		FROM channels c WHERE c.id = ?1 AND c.workspace_id = ?2`, channelID, ws, userID).Scan(&a.Kind, &a.CreatedBy, &a.Member, &a.Encrypted, &a.Name, &a.Archived)
	return a, fail(err)
}

func (s channels) OpenDM(ctx context.Context, ws int64, key string, by int64, members []int64) (int64, bool, error) {
	var id int64
	created := false
	err := s.atomic(ctx, func(s *Store) error {
		// the conflict target must match the partial unique index, WHERE included
		err := s.wr().QueryRowContext(ctx, `INSERT INTO channels (id, workspace_id, kind, dm_key, created_by) VALUES (?, ?, 'dm', ?, ?)
			ON CONFLICT (workspace_id, dm_key) WHERE dm_key IS NOT NULL DO NOTHING RETURNING id`, s.newID(), ws, key, by).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return s.rd().QueryRowContext(ctx, "SELECT id FROM channels WHERE workspace_id = ? AND dm_key = ?", ws, key).Scan(&id)
		}
		if err != nil {
			return err
		}
		created = true
		_, err = s.wr().ExecContext(ctx, `INSERT INTO channel_members (channel_id, user_id, notify_level)
			SELECT ?, value, 'all' FROM json_each(?)`, id, list(members))
		return err
	})
	return id, created, err
}

func (s channels) SetPrefs(ctx context.Context, channelID, userID int64, notifyLevel *string, muted *bool) error {
	return one(s.wr().ExecContext(ctx, `UPDATE channel_members SET notify_level = coalesce(?3, notify_level), muted = coalesce(?4, muted)
		WHERE channel_id = ?1 AND user_id = ?2`, channelID, userID, notifyLevel, muted))
}

func (s channels) CanRead(ctx context.Context, ws, channelID, userID int64) (bool, error) {
	var ok bool
	err := s.rd().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM channels c WHERE c.id = ?1 AND c.workspace_id = ?2
		AND (c.kind = 'public' OR EXISTS (SELECT 1 FROM channel_members m WHERE m.channel_id = c.id AND m.user_id = ?3)))`,
		channelID, ws, userID).Scan(&ok)
	return ok, err
}

func (s channels) CanWrite(ctx context.Context, ws, channelID, userID int64) (bool, error) {
	var ok bool
	err := s.rd().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM channels c JOIN channel_members m ON m.channel_id = c.id
		WHERE c.id = ?1 AND c.workspace_id = ?2 AND m.user_id = ?3 AND c.archived_at IS NULL
		AND (c.kind <> 'dm' OR NOT EXISTS (SELECT 1 FROM channel_members b JOIN users u ON u.id = b.user_id
			WHERE b.channel_id = c.id AND u.bot AND u.id <> ?3)))`,
		channelID, ws, userID).Scan(&ok)
	return ok, err
}
