// Package store is the database behind the server. The open source build has
// one implementation, SQLite (internal/store/sqlite); others live in other
// modules, so this package and model stay outside internal/.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists") // a unique key is taken
	ErrQuota    = errors.New("quota exceeded")
)

// Store is the whole database. Methods outside Tx run on their own and see
// every committed write.
type Store interface {
	Workspaces() WorkspaceStore
	Users() UserStore
	Sessions() SessionStore
	Invites() InviteStore
	Settings() SettingStore
	Channels() ChannelStore
	Messages() MessageStore
	Files() FileStore
	Notify() NotifyStore

	// Tx runs f in one write transaction: commit when f returns nil, rollback
	// otherwise. Inside f use tx only. Write transactions run one at a time,
	// so f does no network calls and nothing slow.
	Tx(ctx context.Context, f func(tx Store) error) error
	Close() error
}

type WorkspaceStore interface {
	// Any says if the server has a workspace yet.
	Any(ctx context.Context) (bool, error)
	Create(ctx context.Context, name string) (int64, error)
	IDs(ctx context.Context) ([]int64, error)
}

type UserStore interface {
	Get(ctx context.Context, id int64) (model.User, error)
	// Create fails with ErrConflict when the email is taken in the workspace, in any case.
	Create(ctx context.Context, ws int64, email, name, passwordHash, role string) (model.User, error)
	// List returns everyone, deactivated people too, so old messages keep their names.
	List(ctx context.Context, ws int64) ([]model.User, error)
	// Login finds an account by email, in any case, in every workspace.
	Login(ctx context.Context, email string) (model.Login, error)
	ByEmail(ctx context.Context, ws int64, email string) (id int64, deactivated bool, err error)
	Reactivate(ctx context.Context, id int64, name, passwordHash, role string) (model.User, error)
	SetPassword(ctx context.Context, ws, id int64, passwordHash string) error
	// Deactivate keeps the first deactivation time.
	Deactivate(ctx context.Context, ws, id int64) error
	// Update changes the name when name is set, and dnd_until when setDND is.
	Update(ctx context.Context, id int64, name *string, setDND bool, dndUntil *time.Time) error
	AvatarID(ctx context.Context, id int64) (*int64, error)
	SetAvatar(ctx context.Context, id int64, fileID *int64) error
	// CountActive counts the ids that are active users of the workspace.
	CountActive(ctx context.Context, ws int64, ids []int64) (int, error)
	Names(ctx context.Context, ids []int64) (map[int64]string, error)
}

type SessionStore interface {
	Create(ctx context.Context, userID int64, tokenHash []byte, platform, device string) error
	// Lookup finds the session of an active user and when it was last seen.
	Lookup(ctx context.Context, tokenHash []byte) (model.Session, time.Time, error)
	Delete(ctx context.Context, id int64) error
	// DeleteForUser drops every session of the user but keep (0 for none).
	DeleteForUser(ctx context.Context, userID, keep int64) error
	Touch(ctx context.Context, ids []int64, at time.Time) error
	DropIdle(ctx context.Context, ws int64, seenBefore time.Time) error
	// ClearPushToken takes token away from the other sessions of the workspace.
	ClearPushToken(ctx context.Context, ws int64, token string, except int64) error
	SetPushToken(ctx context.Context, id int64, token *string) error
	// PushTokens are the tokens of the user's ios and android sessions.
	PushTokens(ctx context.Context, userID int64) ([]model.Token, error)
	// DropPushToken removes a dead token, only if the session still has it.
	DropPushToken(ctx context.Context, id int64, token string) error
}

type InviteStore interface {
	Create(ctx context.Context, ws int64, tokenHash []byte, role string, email *string, by int64, expires time.Time) error
	// Use marks an unused, unexpired invite used. A second Use of it gets ErrNotFound.
	Use(ctx context.Context, tokenHash []byte, now time.Time) (model.Invite, error)
}

type SettingStore interface {
	All(ctx context.Context) ([]model.Setting, error)
	Put(ctx context.Context, ws int64, key string, value []byte, by int64) error
	Delete(ctx context.Context, ws int64, key string) error
}

type ChannelStore interface {
	// List returns the channels of a member with their unread counts.
	List(ctx context.Context, userID int64) ([]model.Channel, error)
	// Get is one channel of List; ErrNotFound when the user is not in it.
	Get(ctx context.Context, userID, channelID int64) (model.Channel, error)
	Public(ctx context.Context, ws, userID int64) ([]model.PublicChannel, error)
	// Create fails with ErrConflict when the name is taken, in any case.
	Create(ctx context.Context, ws int64, kind, name string, by int64) (int64, error)
	// AddMember does nothing for a member. Old messages do not count as unread.
	AddMember(ctx context.Context, channelID, userID int64, notifyLevel string) error
	RemoveMember(ctx context.Context, channelID, userID int64) error
	CreateGeneral(ctx context.Context, ws, adminID int64) error
	JoinGeneral(ctx context.Context, ws, userID int64) error
	MemberIDs(ctx context.Context, channelID int64) ([]int64, error)
	// Access is ErrNotFound when the channel is not in the workspace.
	Access(ctx context.Context, ws, channelID, userID int64) (model.ChannelAccess, error)
	// OpenDM returns the dm of key, making it with its members the first time.
	OpenDM(ctx context.Context, ws int64, key string, by int64, members []int64) (id int64, created bool, err error)
	SetPrefs(ctx context.Context, channelID, userID int64, notifyLevel *string, muted *bool) error
	// CanRead: public channels for the workspace, private ones and dms for members.
	CanRead(ctx context.Context, ws, channelID, userID int64) (bool, error)
	// CanWrite: members of a channel that is not archived.
	CanWrite(ctx context.Context, ws, channelID, userID int64) (bool, error)
}

type MessageStore interface {
	Get(ctx context.Context, id int64) (model.Message, error)
	ByClientID(ctx context.Context, userID int64, clientID string) (model.Message, error)
	// Page returns top level messages with seq below beforeSeq, newest first.
	Page(ctx context.Context, channelID, beforeSeq int64, limit int) ([]model.Message, error)
	// SeqOf is ErrNotFound unless id is a top level message of the channel.
	SeqOf(ctx context.Context, id, channelID int64) (int64, error)
	// Replies returns a thread page after a reply id, oldest first.
	Replies(ctx context.Context, rootID, afterID int64, limit int) ([]model.Message, error)
	// InsertTop gives the message the next seq of its channel, without gaps.
	// ErrConflict: the user already sent this client id.
	InsertTop(ctx context.Context, ws, channelID, userID int64, clientID, body string) (model.Message, error)
	InsertReply(ctx context.Context, ws, channelID, rootID, userID int64, clientID, body string) (model.Message, error)
	// AddMentions writes a row for each mentioned member, never the writer;
	// everyone is <!channel>.
	AddMentions(ctx context.Context, m model.Message, users []int64, everyone bool) error
	// ClearMentions deletes the mentions of a message and returns who they were.
	ClearMentions(ctx context.Context, id int64) ([]int64, error)
	Mentioned(ctx context.Context, id int64) ([]int64, error)
	// Follow makes users and everyone mentioned in the reply follow its thread.
	Follow(ctx context.Context, rootID, replyID int64, users []int64) error
	// FollowAndRead makes the writer of a reply follow the thread, read up to the reply.
	FollowAndRead(ctx context.Context, rootID, userID, replyID int64) error
	// BumpThread counts the reply on its thread; the first reply opens it.
	BumpThread(ctx context.Context, reply model.Message) error
	// RecordChange logs a sync change per message and returns the last rev.
	// It is the last write of its transaction: revs show up in commit order.
	RecordChange(ctx context.Context, ws, channelID int64, ids ...int64) (int64, error)
	// Edit is ErrNotFound for a deleted message.
	Edit(ctx context.Context, id int64, body string) (model.Message, error)
	// Delete empties the message and drops its mentions, reactions and push jobs.
	// It returns false when it was already deleted.
	Delete(ctx context.Context, id int64) (bool, error)
	// React and Unreact return false when nothing changed.
	React(ctx context.Context, id, userID int64, emoji string) (bool, error)
	Unreact(ctx context.Context, id, userID int64, emoji string) (bool, error)
	// ReadChannel moves the read cursor forward, never past last_seq, and closes
	// the push jobs it covers. pushed: one of them was on a phone already.
	// ErrNotFound when the user is not a member.
	ReadChannel(ctx context.Context, channelID, userID, seq int64) (cursor int64, pushed bool, err error)
	// ReadThread is ReadChannel for a followed thread; ErrNotFound when not followed.
	ReadThread(ctx context.Context, rootID, userID, messageID int64) (cursor int64, pushed bool, err error)
	// ChangeRange is the oldest and newest rev of the workspace; nil when empty.
	ChangeRange(ctx context.Context, ws int64) (oldest, newest *int64, err error)
	// Changes returns messages changed after since in the user's channels, once
	// each with its last rev, in rev order.
	Changes(ctx context.Context, ws, since, userID int64, limit int) ([]model.Change, error)
	PruneChanges(ctx context.Context, ws int64, before time.Time) error
	// Search finds messages that have every word, newest first, in the user's
	// channels, below beforeID. Words of two letters and more match as prefixes.
	Search(ctx context.Context, userID int64, words []string, beforeID int64, limit int) ([]model.Message, error)
}

type FileStore interface {
	// Reserve takes size bytes of the workspace quota (0 is no quota) and opens
	// an uploading row. ErrQuota when it does not fit.
	Reserve(ctx context.Context, ws, userID int64, kind, name, mime string, size, quota int64) (int64, error)
	// Ready marks an upload done with its real size and gives the rest of the
	// reservation back. ErrNotFound when cleanup took it.
	Ready(ctx context.Context, ws, id, reserved, size int64, key string) error
	// Cancel drops an upload and gives its reservation back.
	Cancel(ctx context.Context, ws, id, reserved int64) error
	// Attach links ready, unused uploads of the user to a message and returns how many.
	Attach(ctx context.Context, userID, messageID int64, ids []int64) (int, error)
	// The Free methods delete rows, give their bytes back and return the ids,
	// so the files can go after commit.
	Free(ctx context.Context, id int64) ([]int64, error)
	FreeForMessage(ctx context.Context, messageID int64) ([]int64, error)
	FreeStale(ctx context.Context, uploadingBefore, unattachedBefore time.Time) ([]int64, error)
	// Reconcile sets storage_used to the real sum and returns the bytes of ready files.
	Reconcile(ctx context.Context) (int64, error)
	// Meta is a ready file of the workspace.
	Meta(ctx context.Context, ws, id int64) (model.FileMeta, error)
}

type NotifyStore interface {
	// Recipients loads the members of a message's channel, all or only some
	// (only != nil). dm says if the channel is a dm.
	Recipients(ctx context.Context, channelID, messageID, rootID int64, only []int64) (list []model.Recipient, dm bool, err error)
	// UpsertJobs adds jobs. A new message moves an open job's message and count
	// but not its time; a pushed job starts a new round with the new time.
	UpsertJobs(ctx context.Context, jobs []model.Job) error
	// Badge is unread dm messages plus unread mentions, without muted channels.
	Badge(ctx context.Context, userID int64) (int, error)
	Due(ctx context.Context, now time.Time, limit int) ([]model.DueJob, error)
	Drop(ctx context.Context, k model.JobKey) error
	Delay(ctx context.Context, k model.JobKey, runAt time.Time) error
	Pushed(ctx context.Context, k model.JobKey, at time.Time) error
	// DropOld drops pushed jobs of the workspace that started before.
	DropOld(ctx context.Context, ws int64, before time.Time) error
	DropForUser(ctx context.Context, userID int64) error
	// DropPending drops the jobs of a channel that are not pushed yet.
	DropPending(ctx context.Context, userID, channelID int64) error
}
