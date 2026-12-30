// Package store is the database behind the server. The open source build has
// one implementation, SQLite (internal/store/sqlite); others live in other
// modules, so this package and model stay outside internal/.
package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists") // a unique key is taken
	ErrQuota    = errors.New("quota exceeded")
	// ErrLastAdmin: without this account nobody could run the workspace
	ErrLastAdmin = errors.New("the only admin")
)

// Querier runs SQL of the store's own dialect.
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// reaction limits, so one member cannot grow a message for everyone
const MaxOwnReactions, MaxEmojis = 20, 50

// MaxPins per channel keeps its pinned list one short read
const MaxPins = 100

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
	Keys() KeyStore
	Reminders() ReminderStore
	Privacy() PrivacyStore
	Reports() ReportStore

	// SQL is for the Pro module's own pro_ tables, which the store does not know;
	// it reads the other tables, never writes them. Write inside Tx: outside, a
	// write skips the session check.
	SQL() Querier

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
	Get(ctx context.Context, id int64) (model.Workspace, error)
	IDs(ctx context.Context) ([]int64, error)
	// SetLicense keeps the workspace's license file, "" for none.
	SetLicense(ctx context.Context, id int64, license string) error
}

type UserStore interface {
	Get(ctx context.Context, id int64) (model.User, error)
	// Create fails with ErrConflict when the email or nick is taken in the workspace, in any case.
	// An empty nick is stored as null.
	Create(ctx context.Context, ws int64, email, name, nick, passwordHash, role string) (model.User, error)
	// List returns everyone, deactivated people too, so old messages keep their names.
	List(ctx context.Context, ws int64) ([]model.User, error)
	// Login finds an account by email, in any case, in every workspace.
	Login(ctx context.Context, email string) (model.Login, error)
	ByEmail(ctx context.Context, ws int64, email string) (id int64, deactivated bool, err error)
	// ByNick finds who has the nick, in any case, deactivated people too. ErrNotFound for nobody.
	ByNick(ctx context.Context, ws int64, nick string) (int64, error)
	// Reactivate also drops sessions left from before the deactivation.
	Reactivate(ctx context.Context, id int64, name, nick, passwordHash, role string) (model.User, error)
	// SetPassword also drops a reset link the user has.
	SetPassword(ctx context.Context, ws, id int64, passwordHash string) error
	// SetReset gives the user a reset token that works until then; a new one replaces
	// the old. by is the admin who made it, 0 for the server's shell.
	SetReset(ctx context.Context, ws, id int64, tokenHash []byte, until time.Time, by int64) error
	// ResetUser is the user UseReset would take the token of now, without
	// writing; ErrNotFound for none.
	ResetUser(ctx context.Context, tokenHash []byte, now time.Time) (int64, error)
	// UseReset takes the reset token of an active user, once. ErrNotFound when it is
	// used, expired or unknown, or the admin who made it is no longer an active admin.
	UseReset(ctx context.Context, tokenHash []byte, now time.Time) (id, ws int64, err error)
	// Deactivate keeps the first deactivation time, deletes the user's unused
	// invites and closes their requests for old message keys. ErrNotFound for the bot.
	Deactivate(ctx context.Context, ws, id int64) error
	// Update changes the name and nick when they are set, the title when setTitle is
	// (nil clears it), and the dnd when setDND is; a nil dnd ends it.
	Update(ctx context.Context, id int64, name, nick *string, setTitle bool, title *string, setDND bool, dnd *model.DND) error
	AvatarID(ctx context.Context, id int64) (*int64, error)
	SetAvatar(ctx context.Context, id int64, fileID *int64) error
	// CountActive counts the ids that are active users of the workspace.
	CountActive(ctx context.Context, ws int64, ids []int64) (int, error)
	Names(ctx context.Context, ws int64, ids []int64) (map[int64]string, error)
	// Bot is the workspace's budgie user, made the first time. It cannot log in
	// and CountActive does not count it, so no one can add it to a channel or dm.
	Bot(ctx context.Context, ws int64) (model.User, error)
}

// KeyStore keeps users' key pairs. Rows stay as long as the account: devices
// keep old keys to read old messages.
type KeyStore interface {
	// Add stores a new key pair of the user with both of its locks. The older
	// keys lose theirs: nothing should open them from the server any more.
	Add(ctx context.Context, userID int64, box, sign, locked, recoveryLocked string) error
	// Last is the user's current key pair, the newest, with its locks; ErrNotFound for none.
	Last(ctx context.Context, userID int64) (model.Key, error)
	// Relock seals the current key with a new password and clears locked of the
	// older ones, which the new password does not open. ErrConflict when kid is not current.
	Relock(ctx context.Context, userID int64, kid, locked string) error
	// SetRecovery puts a new recovery lock on the current key. ErrConflict when kid is not current.
	SetRecovery(ctx context.Context, userID int64, kid, recoveryLocked string) error
	// Current is the current key of each active user of userIDs, nil for one
	// with no key: messages are not sealed to a deactivated account, which could
	// read them once back.
	Current(ctx context.Context, userIDs []int64) (map[int64]*model.Key, error)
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
	// TrimPushTokens keeps the tokens of session id and of the user's n-1 newest
	// other sessions, and clears the rest.
	TrimPushTokens(ctx context.Context, id int64, n int) error
	// PushTokens are the tokens of the user's ios and android sessions.
	PushTokens(ctx context.Context, userID int64) ([]model.Token, error)
	// DropPushToken removes a dead token, only if the session still has it.
	DropPushToken(ctx context.Context, id int64, token string) error
}

type InviteStore interface {
	Create(ctx context.Context, ws int64, tokenHash []byte, role string, email *string, by int64, expires time.Time) error
	// Valid says if the invite is there, unused and not expired. A read only, so a
	// handler can turn a bad link away before any expensive work.
	Valid(ctx context.Context, tokenHash []byte, now time.Time) (bool, error)
	// Use marks an unused, unexpired invite used. A second Use of it gets ErrNotFound.
	// Valid and Use also need the admin who made it to still be an active admin.
	Use(ctx context.Context, tokenHash []byte, now time.Time) (model.Invite, error)
	// List is the invites of the workspace that Use would still take, oldest first.
	List(ctx context.Context, ws int64, now time.Time) ([]model.Invite, error)
	// Delete removes an unused invite; ErrNotFound when there is none.
	Delete(ctx context.Context, ws, id int64) error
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
	// Only public names count: private channels block no name.
	Create(ctx context.Context, ws int64, kind, name string, by int64) (int64, error)
	// AddMember does nothing for a member. Old messages do not count as unread.
	AddMember(ctx context.Context, channelID, userID int64, notifyLevel string) error
	// RemoveMember also drops the user's push jobs and thread follows in the channel.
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
	// CanWrite: members of a channel that is not archived. In a dm with a bot only the bot writes.
	CanWrite(ctx context.Context, ws, channelID, userID int64) (bool, error)
	// CreateHook makes the webhook's bot user and the webhook together.
	CreateHook(ctx context.Context, ws, channelID int64, name string, tokenHash []byte, secret *string, by int64) (model.Webhook, error)
	// Hook is ErrNotFound for an unknown token hash.
	Hook(ctx context.Context, tokenHash []byte) (model.Webhook, error)
	Hooks(ctx context.Context, ws int64) ([]model.Webhook, error)
	// SetHookToken, UpdateHook and DeleteHook are ErrNotFound when the webhook is not in the workspace.
	SetHookToken(ctx context.Context, ws, id int64, tokenHash []byte) error
	// UpdateHook sets the channel, the secret and the name; the name is the bot user's,
	// so old messages show it too.
	UpdateHook(ctx context.Context, ws, id, channelID int64, name string, secret *string) error
	// DeleteHook keeps the bot user, so old messages keep their name.
	DeleteHook(ctx context.Context, ws, id int64) error
}

type MessageStore interface {
	Get(ctx context.Context, id int64) (model.Message, error)
	ByClientID(ctx context.Context, userID int64, clientID string) (model.Message, error)
	// SetRef points a message at the message it is about.
	SetRef(ctx context.Context, id, ref int64) error
	// Page returns top level messages with seq below beforeSeq, newest first.
	Page(ctx context.Context, channelID, beforeSeq int64, limit int) ([]model.Message, error)
	// SeqOf is ErrNotFound unless id is a top level message of the channel.
	SeqOf(ctx context.Context, id, channelID int64) (int64, error)
	// Replies returns a thread page after a reply id, oldest first.
	Replies(ctx context.Context, rootID, afterID int64, limit int) ([]model.Message, error)
	// InsertTop gives the message the next seq of its channel, without gaps,
	// and moves the writer's read cursor to it. ErrConflict: the user already
	// sent this client id.
	InsertTop(ctx context.Context, ws, channelID, userID int64, clientID, body string) (model.Message, error)
	// InsertCall writes a call's line with an empty body and a client id of its own.
	// It moves the read cursor of members who had read everything; an unread line
	// (started, or missed) moves only the writer's.
	InsertCall(ctx context.Context, ws, channelID, userID int64, call string, unread bool) (model.Message, error)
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
	// SetE2E makes a message encrypted. Its dm stays encrypted from now on.
	SetE2E(ctx context.Context, id int64, env string) error
	// Delete empties the message and drops its mentions, reactions and pin. Its push
	// jobs move to the message before it when they counted more, else they go.
	// It returns false when it was already deleted.
	Delete(ctx context.Context, id int64) (bool, error)
	// React and Unreact return false when nothing changed.
	// React is ErrQuota past MaxOwnReactions per user or MaxEmojis different emoji per message.
	React(ctx context.Context, id, userID int64, emoji string) (bool, error)
	Unreact(ctx context.Context, id, userID int64, emoji string) (bool, error)
	// Pin and Unpin return false when nothing changed; Pin is ErrQuota past MaxPins in the channel.
	Pin(ctx context.Context, id, userID int64) (bool, error)
	Unpin(ctx context.Context, id int64) (bool, error)
	// Pinned is the channel's pinned messages, the last pinned first.
	Pinned(ctx context.Context, channelID int64) ([]model.Message, error)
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
	// an uploading row that already says where its bytes will be: storage, and
	// the key newKey makes from the id. ErrQuota when it does not fit,
	// ErrNotFound when the user's account is deleted.
	Reserve(ctx context.Context, ws, userID int64, kind, name, mime string, size, quota int64,
		storage string, newKey func(id int64) string) (model.StoredFile, error)
	// Ready marks an upload done with its real size and gives the rest of the
	// reservation back. ErrNotFound when cleanup took it.
	Ready(ctx context.Context, ws, id, reserved, size int64) error
	// Cancel drops an upload and gives its reservation back.
	Cancel(ctx context.Context, ws, id, reserved int64) error
	// Attach links ready, unused uploads of the user to a message and returns how many.
	Attach(ctx context.Context, userID, messageID int64, ids []int64) (int, error)
	// The Free methods delete rows, give their bytes back and return where the
	// files were, so they can go after commit.
	Free(ctx context.Context, id int64) ([]model.StoredFile, error)
	FreeForMessage(ctx context.Context, messageID int64) ([]model.StoredFile, error)
	FreeStale(ctx context.Context, uploadingBefore, unattachedBefore time.Time) ([]model.StoredFile, error)
	// FreeForUser frees at most limit uploads of the user, avatars and unfinished ones too.
	FreeForUser(ctx context.Context, ws, userID int64, limit int) ([]model.StoredFile, error)
	// Reconcile sets storage_used to the real sum and returns the bytes of ready files on disk.
	Reconcile(ctx context.Context) (int64, error)
	// Known returns the ids of ids that have a row on disk, in any state.
	Known(ctx context.Context, ids []int64) ([]int64, error)
	// On lists the ready files of a workspace in a storage, by id, after an id.
	On(ctx context.Context, ws int64, storage string, after int64, limit int) ([]model.StoredFile, error)
	// Move points a file at its new place. ErrNotFound when it is not at from
	// any more (deleted, or moved by someone else).
	Move(ctx context.Context, from model.StoredFile, storage, key string) error
	// Use counts the ready files of a workspace per storage.
	Use(ctx context.Context, ws int64) ([]model.StorageUse, error)
	// Meta is a ready file of the workspace.
	Meta(ctx context.Context, ws, id int64) (model.FileMeta, error)
}

// ReminderStore keeps the reminders users set for themselves. A user's methods
// are ErrNotFound for a reminder of someone else.
type ReminderStore interface {
	Create(ctx context.Context, userID, messageID int64, at time.Time) (model.Reminder, error)
	CountPending(ctx context.Context, userID int64) (int, error)
	// List is the open ones (pending and sent) by remind_at, or the last 100 done ones, newest first.
	List(ctx context.Context, userID int64, done bool) ([]model.Reminder, error)
	// Done closes a pending or sent reminder; a pending one then never fires.
	Done(ctx context.Context, userID, id int64, now time.Time) error
	Delete(ctx context.Context, userID, id int64) error

	// Due is the pending reminders whose time came, oldest first. A read: an idle tick takes no write lock.
	Due(ctx context.Context, now time.Time, limit int) ([]model.DueReminder, error)
	MarkSent(ctx context.Context, id int64, now time.Time) error
	// Drop deletes a pending reminder that will not fire.
	Drop(ctx context.Context, id int64) error
	// DropOld deletes sent and done reminders closed before then.
	DropOld(ctx context.Context, before time.Time) error
}

type NotifyStore interface {
	// Recipients loads the members of a message's channel, all or only some
	// (only != nil). dm says if the channel is a dm.
	Recipients(ctx context.Context, channelID, messageID, rootID int64, only []int64) (list []model.Recipient, dm bool, err error)
	// UpsertJobs adds jobs. A new message moves an open job's message and count,
	// and its time only if the new one is sooner; a pushed job starts a new round
	// with the new time. An urgent message makes the job urgent and not held;
	// a held message then does not move the job's message.
	UpsertJobs(ctx context.Context, jobs []model.Job) error
	// Badge is unread dm messages plus unread mentions, without muted channels.
	Badge(ctx context.Context, userID int64) (int, error)
	Due(ctx context.Context, now time.Time, limit int) ([]model.DueJob, error)
	Drop(ctx context.Context, k model.JobKey) error
	Delay(ctx context.Context, k model.JobKey, runAt time.Time) error
	// Hold delays a job and marks it held, for the digest at a dnd mode's break.
	Hold(ctx context.Context, k model.JobKey, runAt time.Time) error
	// Release makes the user's held jobs due now; their dnd changed.
	Release(ctx context.Context, userID int64, now time.Time) error
	Pushed(ctx context.Context, k model.JobKey, at time.Time) error
	// DropOld drops pushed jobs of the workspace that started before.
	DropOld(ctx context.Context, ws int64, before time.Time) error
	DropForUser(ctx context.Context, userID int64) error
	// DropPending drops the jobs of a channel that are not pushed yet.
	DropPending(ctx context.Context, userID, channelID int64) error
	// DropCallPending drops the jobs of a channel that are not pushed yet and wait
	// on a call's started line: the call is over.
	DropCallPending(ctx context.Context, channelID int64) error
}

// PrivacyStore deletes accounts and reads one person's data for their export.
// Every query names the workspace or a user id of it.
type PrivacyStore interface {
	// Footprint counts what CloseAccount and the job after it would delete.
	Footprint(ctx context.Context, ws, userID int64) (model.Footprint, error)
	// CloseAccount empties the user row, ends the sessions and opens the job that
	// deletes the rest. The email and nick are free again and no invite brings the
	// account back. A second call returns the job of the first one, created false.
	// ErrNotFound for the bot and other workspaces; ErrLastAdmin when no other
	// active admin is left. Run it in a transaction with the checks before it.
	CloseAccount(ctx context.Context, ws, userID int64, bySelf bool, total int, now time.Time) (e model.Erasure, created bool, err error)
	Erasures(ctx context.Context, ws int64) ([]model.Erasure, error)
	// DueErasures is the unfinished jobs whose time came, oldest first.
	DueErasures(ctx context.Context, now time.Time) ([]model.Erasure, error)
	// RetryErasure makes an unfinished job due now.
	RetryErasure(ctx context.Context, ws, id int64, now time.Time) error
	ErasureProgress(ctx context.Context, id int64, messages int) error
	ErasureFailed(ctx context.Context, id int64, code string, next time.Time) error
	ErasureFinished(ctx context.Context, id int64, now time.Time) error
	// UserMessages pages the user's live messages by client id, after nil from the start. Call lines are not in it.
	UserMessages(ctx context.Context, ws, userID int64, after []byte, limit int) ([]model.MessageRef, error)
	// BotMessages is live messages of the user's dm with the bot, which only they could read.
	BotMessages(ctx context.Context, ws, userID int64, limit int) ([]model.MessageRef, error)
	// UserReacted pages the messages the user reacted to, by message id.
	UserReacted(ctx context.Context, ws, userID, after int64, limit int) ([]model.MessageRef, error)
	DropReactions(ctx context.Context, userID, messageID int64) error
	// DropTraces deletes the user's mentions, thread follows and channel
	// memberships and returns the channels they left. Dm memberships stay: the
	// others still need to know whose dm it was.
	DropTraces(ctx context.Context, userID int64) ([]int64, error)
	// QueueFiles remembers freed files until FileGone says their bytes are gone too.
	QueueFiles(ctx context.Context, erasureID int64, files []model.StoredFile) error
	QueuedFiles(ctx context.Context, erasureID int64, limit int) ([]model.StoredFile, error)
	FileGone(ctx context.Context, fileID int64) error

	// Export is ErrNotFound when the user has none.
	Export(ctx context.Context, userID int64) (model.Export, error)
	StartExport(ctx context.Context, ws, userID int64, file string, now time.Time) error
	DueExports(ctx context.Context, now time.Time) ([]model.Export, error)
	// ExportReady, ExportLater and ExportFailed are ErrNotFound when file is not
	// the export being made any more, as after the account was deleted.
	ExportReady(ctx context.Context, userID int64, file string, size int64, expires time.Time) error
	ExportLater(ctx context.Context, userID int64, file string, next time.Time) error
	ExportFailed(ctx context.Context, userID int64, file string, expires time.Time) error
	// DropExports deletes expired exports and returns the files of those that stay.
	DropExports(ctx context.Context, now time.Time) (keep []string, err error)
	// OwnMessages calls f for each live message of the user in channels they can still read, oldest first.
	OwnMessages(ctx context.Context, ws, userID int64, f func(model.OwnMessage) error) error
	// OwnFiles is the ready uploads of the user in those channels, unsent ones and the avatar.
	OwnFiles(ctx context.Context, ws, userID int64) ([]model.OwnFile, error)
	OwnReactions(ctx context.Context, ws, userID int64) ([]model.OwnReaction, error)
	OwnSessions(ctx context.Context, userID int64) ([]model.OwnSession, error)
	UserCreated(ctx context.Context, userID int64) (time.Time, error)
}

// ReportStore keeps reports. The admin methods never show or change a report
// about the admin who asks.
type ReportStore interface {
	// Create returns false when the reporter already reported this message, or
	// has an open report about this person.
	Create(ctx context.Context, r model.Report) (id int64, created bool, err error)
	// List is the open ones, or the closed ones, newest first.
	List(ctx context.Context, ws, admin int64, closed bool) ([]model.Report, error)
	Get(ctx context.Context, ws, admin, id int64) (model.Report, error)
	Close(ctx context.Context, ws, admin, id int64, now time.Time) error
	// Admins is the active admins of the workspace but except.
	Admins(ctx context.Context, ws, except int64) ([]int64, error)
	// DropClosed deletes reports closed before then.
	DropClosed(ctx context.Context, before time.Time) error
}
