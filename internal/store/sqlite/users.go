package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

type workspaces struct{ *Store }

func (s workspaces) Any(ctx context.Context) (bool, error) {
	var ok bool
	err := s.rd().QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM workspaces)").Scan(&ok)
	return ok, err
}

func (s workspaces) Create(ctx context.Context, name string) (int64, error) {
	var id int64
	err := s.atomic(ctx, func(s *Store) error {
		// the uid is model.RelayUID of the secret
		return s.wr().QueryRowContext(ctx, `WITH s (secret) AS (SELECT lower(hex(randomblob(32))))
			INSERT INTO workspaces (id, name, relay_secret, uid, secret)
			SELECT ?, ?, secret, substr(lower(hex(sha256(secret))), 1, 32), lower(hex(randomblob(32))) FROM s
			RETURNING id`, s.newID(), name).Scan(&id)
	})
	return id, err
}

func (s workspaces) Get(ctx context.Context, id int64) (model.Workspace, error) {
	w := model.Workspace{ID: id}
	err := s.rd().QueryRowContext(ctx, "SELECT uid, name, relay_secret, secret, license FROM workspaces WHERE id = ?", id).
		Scan(&w.UID, &w.Name, &w.RelaySecret, &w.Secret, &w.License)
	return w, fail(err)
}

func (s workspaces) SetLicense(ctx context.Context, id int64, license string) error {
	return one(s.wr().ExecContext(ctx, "UPDATE workspaces SET license = ? WHERE id = ?", license, id))
}

func (s workspaces) IDs(ctx context.Context) ([]int64, error) {
	return query(ctx, s.rd(), scanInt, "SELECT id FROM workspaces ORDER BY id")
}

type users struct{ *Store }

const userCols = `id, workspace_id, CASE WHEN deleted_at IS NULL THEN email ELSE '' END, display_name, role, dnd_since, dnd_until, dnd_mode, deactivated_at IS NOT NULL,
	CASE WHEN avatar_file_id IS NULL THEN NULL ELSE '/api/files/' || avatar_file_id END,
	(SELECT json_object('box', k.box, 'sign', k.sign) FROM user_keys k
		WHERE k.user_id = users.id ORDER BY k.id DESC LIMIT 1), bot, nick, title, deleted_at IS NOT NULL`

func scanUser(r *sql.Rows) (model.User, error) {
	var u model.User
	var key *string
	var since, until *time.Time
	var mode string
	err := r.Scan(&u.ID, &u.WorkspaceID, &u.Email, &u.DisplayName, &u.Role, &since, &until, &mode, &u.Deactivated, &u.AvatarURL, &key, &u.Bot, &u.Nick, &u.Title, &u.Deleted)
	u.DND = model.NewDND(since, until, mode)
	if key != nil {
		var k struct{ Box, Sign string }
		if err := json.Unmarshal([]byte(*key), &k); err != nil {
			return u, err
		}
		u.Key, _ = json.Marshal(map[string]string{"kid": model.KeyID(k.Box, k.Sign), "box": k.Box, "sign": k.Sign})
	}
	return u, err
}

// oneUser runs a query that returns at most one user.
func oneUser(ctx context.Context, q querier, sqlText string, args ...any) (model.User, error) {
	list, err := query(ctx, q, scanUser, sqlText, args...)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return model.User{}, fail(err)
	}
	return list[0], nil
}

func (s users) Get(ctx context.Context, id int64) (model.User, error) {
	return oneUser(ctx, s.rd(), "SELECT "+userCols+" FROM users WHERE id = ?", id)
}

func (s users) Create(ctx context.Context, ws int64, email, name, nick, passwordHash, role string) (model.User, error) {
	var u model.User
	err := s.atomic(ctx, func(s *Store) error {
		var err error
		u, err = oneUser(ctx, s.wr(), `INSERT INTO users (id, workspace_id, email, display_name, nick, password_hash, role)
			VALUES (?, ?, ?, ?, nullif(?, ''), ?, ?) RETURNING `+userCols, s.newID(), ws, email, name, nick, passwordHash, role)
		return err
	})
	return u, err
}

func (s users) List(ctx context.Context, ws int64) ([]model.User, error) {
	return query(ctx, s.rd(), scanUser, "SELECT "+userCols+" FROM users WHERE workspace_id = ? ORDER BY id", ws)
}

// ponytail: no workspace in the lookup, so lower(email) scans users; fine with one workspace
// per server, needs the workspace (or an index on lower(email)) once a server hosts many
func (s users) Login(ctx context.Context, email string) (model.Login, error) {
	var l model.Login
	err := s.rd().QueryRowContext(ctx, `SELECT id, workspace_id, password_hash, deactivated_at IS NOT NULL
		FROM users WHERE lower(email) = lower(?) AND NOT bot`, email).Scan(&l.ID, &l.WorkspaceID, &l.PasswordHash, &l.Deactivated)
	return l, fail(err)
}

func (s users) ByEmail(ctx context.Context, ws int64, email string) (int64, bool, error) {
	var id int64
	var deactivated bool
	err := s.rd().QueryRowContext(ctx, `SELECT id, deactivated_at IS NOT NULL FROM users
		WHERE workspace_id = ? AND lower(email) = lower(?)`, ws, email).Scan(&id, &deactivated)
	return id, deactivated, fail(err)
}

func (s users) ByNick(ctx context.Context, ws int64, nick string) (int64, error) {
	var id int64
	err := s.rd().QueryRowContext(ctx, "SELECT id FROM users WHERE workspace_id = ? AND lower(nick) = lower(?)", ws, nick).Scan(&id)
	return id, fail(err)
}

func (s users) Reactivate(ctx context.Context, id int64, name, nick, passwordHash, role string) (model.User, error) {
	var u model.User
	err := s.atomic(ctx, func(s *Store) error {
		// old sessions do not come back with the account
		if _, err := s.wr().ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", id); err != nil {
			return err
		}
		var err error
		// a reset link made before the deactivation does not work after it
		u, err = oneUser(ctx, s.wr(), `UPDATE users SET deactivated_at = NULL, display_name = ?, nick = nullif(?, ''), password_hash = ?, role = ?,
			reset_hash = NULL, reset_until = NULL, reset_by = NULL WHERE id = ? RETURNING `+userCols, name, nick, passwordHash, role, id)
		return err
	})
	return u, err
}

func (s users) SetPassword(ctx context.Context, ws, id int64, passwordHash string) error {
	return one(s.wr().ExecContext(ctx, `UPDATE users SET password_hash = ?, reset_hash = NULL, reset_until = NULL, reset_by = NULL
		WHERE id = ? AND workspace_id = ?`, passwordHash, id, ws))
}

func (s users) SetReset(ctx context.Context, ws, id int64, tokenHash []byte, until time.Time, by int64) error {
	return one(s.wr().ExecContext(ctx, `UPDATE users SET reset_hash = ?, reset_until = ?, reset_by = nullif(?, 0)
		WHERE id = ? AND workspace_id = ? AND deactivated_at IS NULL AND NOT bot`, tokenHash, until, by, id, ws))
}

// resettable is a user whose reset token is ?1 and still works at ?2.
const resettable = `reset_hash = ?1 AND reset_until > ?2 AND deactivated_at IS NULL AND (reset_by IS NULL OR EXISTS
	(SELECT 1 FROM users a WHERE a.id = users.reset_by AND a.role = 'admin' AND a.deactivated_at IS NULL))`

func (s users) ResetUser(ctx context.Context, tokenHash []byte, now time.Time) (int64, error) {
	var id int64
	err := s.rd().QueryRowContext(ctx, "SELECT id FROM users WHERE "+resettable, tokenHash, now).Scan(&id)
	return id, fail(err)
}

func (s users) UseReset(ctx context.Context, tokenHash []byte, now time.Time) (int64, int64, error) {
	var id, ws int64
	err := s.wr().QueryRowContext(ctx, `UPDATE users SET reset_hash = NULL, reset_until = NULL, reset_by = NULL
		WHERE `+resettable+` RETURNING id, workspace_id`, tokenHash, now).Scan(&id, &ws)
	return id, ws, fail(err)
}

func (s users) Deactivate(ctx context.Context, ws, id int64) error {
	return s.atomic(ctx, func(s *Store) error {
		if err := one(s.wr().ExecContext(ctx, `UPDATE users SET deactivated_at = coalesce(deactivated_at, ?)
			WHERE id = ? AND workspace_id = ? AND NOT bot`, time.Now(), id, ws)); err != nil {
			return err
		}
		// unused links go too, so they do not come back with the account
		if _, err := s.wr().ExecContext(ctx, "DELETE FROM invites WHERE created_by = ? AND used_at IS NULL", id); err != nil {
			return err
		}
		// same for reset links this admin made
		_, err := s.wr().ExecContext(ctx, `UPDATE users SET reset_hash = NULL, reset_until = NULL, reset_by = NULL
			WHERE workspace_id = ? AND reset_by = ?`, ws, id)
		return err
	})
}

func (s users) Update(ctx context.Context, id int64, name, nick *string, setTitle bool, title *string, setDND bool, dnd *model.DND) error {
	var since, until *time.Time
	var mode string
	if dnd != nil {
		since, until, mode = &dnd.Since, dnd.Until, dnd.Mode
	}
	_, err := s.wr().ExecContext(ctx, `UPDATE users SET display_name = coalesce(?2, display_name),
		dnd_since = CASE WHEN ?3 THEN ?4 ELSE dnd_since END,
		dnd_until = CASE WHEN ?3 THEN ?5 ELSE dnd_until END,
		dnd_mode = CASE WHEN ?3 THEN ?6 ELSE dnd_mode END,
		nick = coalesce(?7, nick),
		title = CASE WHEN ?8 THEN ?9 ELSE title END WHERE id = ?1`, id, name, setDND, since, until, mode, nick, setTitle, title)
	return err
}

func (s users) Bot(ctx context.Context, ws int64) (model.User, error) {
	// no password, so no login matches it. The email is empty: no real
	// account can have that, so nobody can take the bot's place in the email index
	err := s.atomic(ctx, func(s *Store) error {
		_, err := s.wr().ExecContext(ctx, `INSERT INTO users (id, workspace_id, email, display_name, password_hash, role, bot)
			VALUES (?, ?, '', 'Budgie', '', 'member', 1) ON CONFLICT DO NOTHING`, s.newID(), ws)
		return err
	})
	if err != nil {
		return model.User{}, err
	}
	return oneUser(ctx, s.wr(), "SELECT "+userCols+" FROM users WHERE workspace_id = ? AND bot AND email = ''", ws)
}

func (s users) AvatarID(ctx context.Context, id int64) (*int64, error) {
	var file *int64
	err := s.rd().QueryRowContext(ctx, "SELECT avatar_file_id FROM users WHERE id = ?", id).Scan(&file)
	return file, fail(err)
}

func (s users) SetAvatar(ctx context.Context, id int64, fileID *int64) error {
	_, err := s.wr().ExecContext(ctx, "UPDATE users SET avatar_file_id = ? WHERE id = ?", fileID, id)
	return err
}

func (s users) CountActive(ctx context.Context, ws int64, ids []int64) (int, error) {
	var n int
	err := s.rd().QueryRowContext(ctx, `SELECT count(*) FROM users WHERE workspace_id = ? AND deactivated_at IS NULL AND NOT bot
		AND id IN (SELECT value FROM json_each(?))`, ws, list(ids)).Scan(&n)
	return n, err
}

func (s users) Names(ctx context.Context, ws int64, ids []int64) (map[int64]string, error) {
	type row struct {
		id   int64
		name string
	}
	rows, err := query(ctx, s.rd(), func(r *sql.Rows) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.name)
	}, "SELECT id, display_name FROM users WHERE workspace_id = ? AND id IN (SELECT value FROM json_each(?))", ws, list(ids))
	names := map[int64]string{}
	for _, x := range rows {
		names[x.id] = x.name
	}
	return names, err
}

type keys struct{ *Store }

const keyCols = "id, box, sign, locked, recovery_locked, created_at"

func scanKey(r *sql.Rows) (model.Key, error) {
	var k model.Key
	err := r.Scan(&k.ID, &k.Box, &k.Sign, &k.Locked, &k.RecoveryLocked, &k.CreatedAt)
	k.Kid = model.KeyID(k.Box, k.Sign)
	return k, err
}

func (s keys) Add(ctx context.Context, userID int64, box, sign, locked, recoveryLocked string) error {
	return s.atomic(ctx, func(s *Store) error {
		if _, err := s.wr().ExecContext(ctx, "UPDATE user_keys SET locked = NULL, recovery_locked = NULL WHERE user_id = ?",
			userID); err != nil {
			return err
		}
		_, err := s.wr().ExecContext(ctx, `INSERT INTO user_keys (id, user_id, box, sign, locked, recovery_locked)
			VALUES (?, ?, ?, ?, ?, ?)`, s.newID(), userID, box, sign, locked, recoveryLocked)
		return err
	})
}

func (s keys) Last(ctx context.Context, userID int64) (model.Key, error) {
	list, err := query(ctx, s.rd(), scanKey, "SELECT "+keyCols+" FROM user_keys WHERE user_id = ? ORDER BY id DESC LIMIT 1", userID)
	if err == nil && len(list) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return model.Key{}, err
	}
	return list[0], nil
}

// last is the current key read inside a write, checked against kid.
func (s keys) last(ctx context.Context, userID int64, kid string) (int64, error) {
	list, err := query(ctx, s.wr(), scanKey, "SELECT "+keyCols+" FROM user_keys WHERE user_id = ? ORDER BY id DESC LIMIT 1", userID)
	switch {
	case err != nil:
		return 0, err
	case len(list) == 0 || list[0].Kid != kid:
		return 0, store.ErrConflict
	}
	return list[0].ID, nil
}

func (s keys) Relock(ctx context.Context, userID int64, kid, locked string) error {
	return s.atomic(ctx, func(s *Store) error {
		id, err := keys{s}.last(ctx, userID, kid)
		if err != nil {
			return err
		}
		if _, err := s.wr().ExecContext(ctx, "UPDATE user_keys SET locked = NULL WHERE user_id = ? AND id <> ?", userID, id); err != nil {
			return err
		}
		_, err = s.wr().ExecContext(ctx, "UPDATE user_keys SET locked = ? WHERE id = ?", locked, id)
		return err
	})
}

func (s keys) SetRecovery(ctx context.Context, userID int64, kid, recoveryLocked string) error {
	return s.atomic(ctx, func(s *Store) error {
		id, err := keys{s}.last(ctx, userID, kid)
		if err != nil {
			return err
		}
		_, err = s.wr().ExecContext(ctx, "UPDATE user_keys SET recovery_locked = ? WHERE id = ?", recoveryLocked, id)
		return err
	})
}

func (s keys) Current(ctx context.Context, userIDs []int64) (map[int64]*model.Key, error) {
	type row struct {
		user      int64
		box, sign *string
	}
	rows, err := query(ctx, s.rd(), func(r *sql.Rows) (row, error) {
		var x row
		return x, r.Scan(&x.user, &x.box, &x.sign)
	}, `SELECT u.id, k.box, k.sign FROM users u
		LEFT JOIN user_keys k ON k.id = (SELECT max(id) FROM user_keys WHERE user_id = u.id)
		WHERE u.id IN (SELECT value FROM json_each(?)) AND u.deactivated_at IS NULL`, list(userIDs))
	out := map[int64]*model.Key{}
	for _, x := range rows {
		out[x.user] = nil
		if x.box != nil {
			out[x.user] = &model.Key{Kid: model.KeyID(*x.box, *x.sign), Box: *x.box, Sign: *x.sign}
		}
	}
	return out, err
}

type sessions struct{ *Store }

func (s sessions) Create(ctx context.Context, userID int64, tokenHash []byte, platform, device string) error {
	return s.atomic(ctx, func(s *Store) error {
		_, err := s.wr().ExecContext(ctx, `INSERT INTO sessions (id, user_id, token_hash, platform, device_name)
			VALUES (?, ?, ?, ?, ?)`, s.newID(), userID, tokenHash, platform, device)
		return err
	})
}

func (s sessions) Lookup(ctx context.Context, tokenHash []byte) (model.Session, time.Time, error) {
	var se model.Session
	var lastSeen time.Time
	err := s.rd().QueryRowContext(ctx, `SELECT s.id, s.user_id, u.workspace_id, u.role, s.platform, s.last_seen_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND u.deactivated_at IS NULL`, tokenHash).
		Scan(&se.ID, &se.UserID, &se.WorkspaceID, &se.Role, &se.Platform, &lastSeen)
	return se, lastSeen, fail(err)
}

func (s sessions) Delete(ctx context.Context, id int64) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM sessions WHERE id = ?", id)
	return err
}

func (s sessions) DeleteForUser(ctx context.Context, userID, keep int64) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ? AND id <> ?", userID, keep)
	return err
}

func (s sessions) Touch(ctx context.Context, ids []int64, at time.Time) error {
	_, err := s.wr().ExecContext(ctx, "UPDATE sessions SET last_seen_at = ? WHERE id IN (SELECT value FROM json_each(?))", at, list(ids))
	return err
}

func (s sessions) DropIdle(ctx context.Context, ws int64, seenBefore time.Time) error {
	_, err := s.wr().ExecContext(ctx, `DELETE FROM sessions WHERE last_seen_at < ?
		AND user_id IN (SELECT id FROM users WHERE workspace_id = ?)`, seenBefore, ws)
	return err
}

func (s sessions) ClearPushToken(ctx context.Context, ws int64, token string, except int64) error {
	_, err := s.wr().ExecContext(ctx, `UPDATE sessions SET push_token = NULL WHERE push_token = ? AND id <> ?
		AND user_id IN (SELECT id FROM users WHERE workspace_id = ?)`, token, except, ws)
	return err
}

func (s sessions) SetPushToken(ctx context.Context, id int64, token *string) error {
	_, err := s.wr().ExecContext(ctx, "UPDATE sessions SET push_token = ? WHERE id = ?", token, id)
	return err
}

func (s sessions) TrimPushTokens(ctx context.Context, id int64, n int) error {
	_, err := s.wr().ExecContext(ctx, `WITH mine AS (SELECT id FROM sessions WHERE push_token IS NOT NULL AND id <> ?1
			AND user_id = (SELECT user_id FROM sessions WHERE id = ?1))
		UPDATE sessions SET push_token = NULL WHERE id IN (SELECT id FROM mine)
			AND id NOT IN (SELECT id FROM mine ORDER BY id DESC LIMIT ?2)`, id, n-1)
	return err
}

func (s sessions) PushTokens(ctx context.Context, userID int64) ([]model.Token, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.Token, error) {
		var t model.Token
		return t, r.Scan(&t.SessionID, &t.Platform, &t.Value)
	}, `SELECT id, platform, push_token FROM sessions
		WHERE user_id = ? AND push_token IS NOT NULL AND platform IN ('ios', 'android') ORDER BY id`, userID)
}

func (s sessions) DropPushToken(ctx context.Context, id int64, token string) error {
	_, err := s.wr().ExecContext(ctx, "UPDATE sessions SET push_token = NULL WHERE id = ? AND push_token = ?", id, token)
	return err
}

type invites struct{ *Store }

func (s invites) Create(ctx context.Context, ws int64, tokenHash []byte, role string, email *string, by int64, expires time.Time) error {
	return s.atomic(ctx, func(s *Store) error {
		_, err := s.wr().ExecContext(ctx, `INSERT INTO invites (id, workspace_id, token_hash, role, email, created_by, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, s.newID(), ws, tokenHash, role, email, by, expires)
		return err
	})
}

// usable: unused, not expired, and its admin is still an active admin, so a
// deactivated admin's links die with the account. now is ?2.
const usable = `used_at IS NULL AND expires_at > ?2 AND EXISTS (SELECT 1 FROM users u
	WHERE u.id = invites.created_by AND u.role = 'admin' AND u.deactivated_at IS NULL)`

func (s invites) Valid(ctx context.Context, tokenHash []byte, now time.Time) (bool, error) {
	var ok bool
	err := s.rd().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM invites
		WHERE token_hash = ?1 AND `+usable+`)`, tokenHash, now).Scan(&ok)
	return ok, err
}

// Use is one statement, so a second accept of the same link finds it used.
func (s invites) Use(ctx context.Context, tokenHash []byte, now time.Time) (model.Invite, error) {
	var in model.Invite
	err := s.wr().QueryRowContext(ctx, `UPDATE invites SET used_at = ?2
		WHERE token_hash = ?1 AND `+usable+`
		RETURNING id, workspace_id, role, email`, tokenHash, now).Scan(&in.ID, &in.WorkspaceID, &in.Role, &in.Email)
	return in, fail(err)
}

func (s invites) List(ctx context.Context, ws int64, now time.Time) ([]model.Invite, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.Invite, error) {
		var in model.Invite
		return in, r.Scan(&in.ID, &in.WorkspaceID, &in.Role, &in.Email, &in.CreatedBy, &in.ExpiresAt)
	}, `SELECT id, workspace_id, role, email, created_by, expires_at FROM invites
		WHERE workspace_id = ?1 AND `+usable+` ORDER BY id`, ws, now)
}

func (s invites) Delete(ctx context.Context, ws, id int64) error {
	return one(s.wr().ExecContext(ctx, "DELETE FROM invites WHERE workspace_id = ? AND id = ? AND used_at IS NULL", ws, id))
}

type settings struct{ *Store }

func (s settings) All(ctx context.Context) ([]model.Setting, error) {
	return query(ctx, s.rd(), func(r *sql.Rows) (model.Setting, error) {
		var st model.Setting
		return st, r.Scan(&st.WorkspaceID, &st.Key, &st.Value)
	}, "SELECT workspace_id, key, value FROM settings")
}

func (s settings) Put(ctx context.Context, ws int64, key string, value []byte, by int64) error {
	_, err := s.wr().ExecContext(ctx, `INSERT INTO settings (workspace_id, key, value, updated_by) VALUES (?, ?, ?, ?)
		ON CONFLICT (workspace_id, key) DO UPDATE
		SET value = excluded.value, updated_by = excluded.updated_by, updated_at = ?5`, ws, key, string(value), by, time.Now())
	return err
}

func (s settings) Delete(ctx context.Context, ws int64, key string) error {
	_, err := s.wr().ExecContext(ctx, "DELETE FROM settings WHERE workspace_id = ? AND key = ?", ws, key)
	return err
}
