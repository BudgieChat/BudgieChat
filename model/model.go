// Package model holds the data the store reads and writes, shaped as clients see it.
// It is outside internal/ so a store from another module can use it.
package model

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"time"

	"golang.org/x/crypto/blake2b"
)

// User is what clients see.
type User struct {
	ID          int64   `json:"id,string"`
	WorkspaceID int64   `json:"-"`
	Email       string  `json:"email"`
	DisplayName string  `json:"display_name"`
	Role        string  `json:"role"`
	DND         *DND    `json:"dnd"` // null: off
	Deactivated bool    `json:"deactivated"`
	Deleted     bool    `json:"deleted,omitempty"` // the account is gone; the row only names old mentions
	AvatarURL   *string `json:"avatar_url"`        // null: draw the initials. The url has the file id, so it never changes.
	// Key is the current key pair, {"kid","box","sign"}; null for someone who never set a password since the upgrade
	Key json.RawMessage `json:"key"`
	Bot bool            `json:"bot,omitempty"` // budgie, which posts reminders
	// Nick is the mention handle, lower case and unique in the workspace; null for the bot and older accounts
	Nick  *string `json:"nick"`
	Title *string `json:"title"` // null: none
}

// DND is a user's do not disturb. Until nil means until they turn it off; a
// past Until means it is over. Mode "" is plain dnd; the Pro module adds the
// others and the server does not know what they mean.
type DND struct {
	Since time.Time  `json:"since"`
	Until *time.Time `json:"until"`
	Mode  string     `json:"mode"`
}

// NewDND is the DND of the users columns; nil when since is null.
func NewDND(since, until *time.Time, mode string) *DND {
	if since == nil {
		return nil
	}
	return &DND{Since: *since, Until: until, Mode: mode}
}

// Login is what a login checks.
type Login struct {
	ID, WorkspaceID int64
	PasswordHash    []byte
	Deactivated     bool
}

// Session is the logged in device of a request.
type Session struct {
	ID          int64
	UserID      int64
	WorkspaceID int64
	Role        string
	Platform    string // macos, ios, android or web
}

// Workspace is one team on the server. UID is RelayUID(RelaySecret) and the same
// forever; pushes carry it, apps match it to an account.
type Workspace struct {
	ID   int64  `json:"-"`
	UID  string `json:"uid"`
	Name string `json:"name"`
	// RelaySecret proves the uid to the push relay; it never goes to clients
	RelaySecret string `json:"-"`
	// Secret never leaves the server; it keys the fake salts of unknown emails
	Secret string `json:"-"`
	// License is the Pro license file an admin uploaded, "" for none
	License string `json:"-"`
}

// RelayUID is the workspace uid that belongs to a relay secret: the first 32 hex
// characters of its sha256. The relay checks a push with it and keeps nothing.
func RelayUID(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:16])
}

// Key is one of a user's key pairs, base64. Kid is its fingerprint (KeyID);
// ID is only the row.
type Key struct {
	ID             int64     `json:"-"`
	Kid            string    `json:"kid"`
	Box            string    `json:"box"`             // X-Wing public key
	Sign           string    `json:"sign"`            // Ed25519 public key
	Locked         *string   `json:"locked"`          // both secret keys, sealed with the key the password gives
	RecoveryLocked *string   `json:"recovery_locked"` // the same, sealed with the recovery code; null for none
	CreatedAt      time.Time `json:"created_at"`
}

// KeyID is the kid of a key pair: 16 bytes of BLAKE2b over "budgie kid v6",
// box and sign, in lower case hex. The same kid is always the same key; ""
// for base64 that does not decode.
func KeyID(box, sign string) string {
	b, err1 := base64.StdEncoding.DecodeString(box)
	s, err2 := base64.StdEncoding.DecodeString(sign)
	if err1 != nil || err2 != nil {
		return ""
	}
	h, _ := blake2b.New(16, nil)
	h.Write([]byte("budgie kid v6"))
	h.Write(b)
	h.Write(s)
	return hex.EncodeToString(h.Sum(nil))
}

// Invite is a link that is not used yet.
type Invite struct {
	ID, WorkspaceID int64
	Role            string
	Email           *string // only this email can use it
	CreatedBy       int64
	ExpiresAt       time.Time
}

// Setting is one row of the settings table: a value that differs from the default.
type Setting struct {
	WorkspaceID int64
	Key         string
	Value       []byte // json
}

// Channel is one channel as one member sees it.
type Channel struct {
	ID          int64    `json:"id,string"`
	Kind        string   `json:"kind"`
	Name        *string  `json:"name"`                 // null for dms
	MemberIDs   []string `json:"member_ids,omitempty"` // dms only
	LastSeq     int64    `json:"last_seq"`
	LastReadSeq int64    `json:"last_read_seq"`
	NotifyLevel string   `json:"notify_level"`
	Muted       bool     `json:"muted"`
	Archived    bool     `json:"archived"`
	Encrypted   bool     `json:"encrypted"`         // dms only: plain messages are refused
	CreatedBy   int64    `json:"created_by,string"` // with admins, the one who may remove members

	// unread top level messages are last_seq - last_read_seq; these are the rest.
	// A deleted message keeps its seq, so it counts until it is read: counting
	// live messages would mean a scan per channel on every list.
	Mentions       int `json:"mention_count"`        // unread top level messages that mention you
	ThreadUnread   int `json:"thread_unread"`        // followed threads with unread replies
	ThreadMentions int `json:"thread_mention_count"` // unread replies that mention you
}

// PublicChannel is one row of the browse list.
type PublicChannel struct {
	ID     int64  `json:"id,string"`
	Name   string `json:"name"`
	Joined bool   `json:"joined"`
}

// ChannelAccess is what the channel endpoints check before they act.
type ChannelAccess struct {
	Kind      string
	Name      string // "" for dms
	CreatedBy int64
	Member    bool
	Encrypted bool
	Archived  bool
}

// Webhook posts into one channel as its own bot user, UserID. Name is that user's.
// Secret checks the signature of a sender that signs; nil: not checked. Paused:
// its channel is archived, so posts get 404 until it is unarchived.
type Webhook struct {
	ID, WorkspaceID, ChannelID, UserID int64
	Name                               string
	Secret                             *string
	Paused                             bool
	CreatedBy                          int64
	CreatedAt                          time.Time
}

// Message is what clients get.
type Message struct {
	ID        int64  `json:"id,string"`
	ChannelID int64  `json:"channel_id,string"`
	UserID    int64  `json:"user_id,string"`
	ParentID  *int64 `json:"parent_id,string"` // thread root, null for top level messages
	// who wrote the root and its client_id, for a reply: an encrypted reply signs them, so a
	// client sees when the server shows it under another root
	ParentUserID   *int64     `json:"parent_user_id,omitempty,string"`
	ParentClientID string     `json:"parent_client_id,omitempty"`
	Seq            *int64     `json:"seq"` // null for thread replies
	ClientID       string     `json:"client_id"`
	Body           string     `json:"body"` // raw markdown, empty when deleted
	EditedAt       *time.Time `json:"edited_at"`
	Deleted        bool       `json:"deleted"`
	CreatedAt      time.Time  `json:"created_at"`

	// thread meta lives in the threads table; a reply does not touch its root row
	ReplyCount  int        `json:"reply_count"`
	LastReplyAt *time.Time `json:"last_reply_at"`

	// [{"emoji": "👍", "user_ids": ["1", "8"]}], in the order they were first used
	Reactions json.RawMessage `json:"reactions"`
	// [{"id": "3", "name": "a.png", "mime": "image/png", "size": 1200}]
	Files json.RawMessage `json:"files"`

	// E2E is an encrypted message: {"v","kid","nonce","ct","sig","keys":[{"user_id","kid","enc"}]}.
	// Null for plain ones.
	E2E json.RawMessage `json:"e2e"`

	// RefID is the message a budgie reminder is about
	RefID *int64 `json:"ref_id,omitempty,string"`

	// Call is a line the server writes about a call, see CallLine. Its body is empty
	// and clients write the text.
	Call json.RawMessage `json:"call,omitempty"`

	PinnedBy *int64 `json:"pinned_by,string"` // who pinned it to its channel, null when not pinned
}

// CallLine is what a message says about a call.
type CallLine struct {
	Event   string `json:"event"` // started or ended
	By      int64  `json:"by,string"`
	Seconds *int   `json:"seconds,omitempty"` // ended only
	People  *int   `json:"people,omitempty"`  // ended only: how many different people joined
	Missed  bool   `json:"missed,omitempty"`  // ended only: a dm of two that only the caller joined
}

// Change is one message of a sync page with its last rev.
type Change struct {
	Rev     int64   `json:"rev"`
	Message Message `json:"message"`
}

// FileMeta is what a download checks and sends.
type FileMeta struct {
	Name, Mime, Kind string
	UploaderID       int64
	ChannelID        *int64 // the channel of its message; nil until attached and for avatars
	CreatedAt        time.Time
	StoredFile
}

// StoredFile is where the bytes of a file are: Storage is disk or s3, Key the
// path inside it (for s3 the bucket, then the object key).
type StoredFile struct {
	ID           int64
	WS           int64
	Storage, Key string
	Size         int64
}

// StorageUse is how many ready files of a workspace one storage holds.
type StorageUse struct {
	Storage string `json:"storage"`
	Files   int64  `json:"files"`
	Bytes   int64  `json:"bytes"`
}

// Recipient is one member of the channel, as the message finds them.
type Recipient struct {
	UserID      int64
	Deactivated bool
	Muted       bool
	DND         *DND
	NotifyLevel string // all, mentions or none
	Follows     bool   // follows the thread of a reply
	Mentioned   bool   // has a mention row: @them, @channel, or @here while online
}

// JobKey is one push job: a user and a channel, or a thread when RootID is set.
type JobKey struct{ UserID, ChannelID, RootID int64 }

// Reminder is one a user set for themselves on a message. The message's
// channel is not in it: the client asks GET /api/messages/{id}, which checks access.
type Reminder struct {
	ID        int64      `json:"id,string"`
	MessageID int64      `json:"message_id,string"`
	RemindAt  time.Time  `json:"remind_at"`
	State     string     `json:"state"` // pending, sent or done
	SentAt    *time.Time `json:"sent_at"`
	DoneAt    *time.Time `json:"done_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// DueReminder is a pending reminder whose time came.
type DueReminder struct {
	ID, UserID, MessageID, WS int64
	Deactivated               bool
}

// Job is a pending notification to add or bump.
type Job struct {
	UserID, ChannelID, RootID, MessageID int64
	RunAt                                time.Time
	Urgent                               bool // a "notify anyway" dm
	Held                                 bool // a dnd mode keeps it for the next break
}

// DueJob is a job whose time came, with what the worker needs to decide and push.
type DueJob struct {
	UserID, ChannelID, RootID, MessageID int64
	Count                                int
	CreatedAt                            time.Time
	WS                                   int64
	Read, Deleted, Deactivated           bool
	Urgent, Held                         bool
	DND                                  *DND
}

// Token is the push token of one mobile session.
type Token struct {
	SessionID int64
	Platform  string // ios or android
	Value     string
}

// Valid says the token looks like one its platform gives: hex from APNs,
// [0-9A-Za-z_:-] from FCM. Anything else would be odd bytes sent to a relay.
func (t Token) Valid() bool {
	if t.Value == "" || len(t.Value) > 4096 {
		return false
	}
	for _, c := range t.Value {
		ok := '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
		if t.Platform == "android" {
			ok = ok || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '_' || c == ':' || c == '-'
		} else if t.Platform != "ios" {
			return false
		}
		if !ok {
			return false
		}
	}
	return true
}

// Erasure is the deletion of an account's messages and files, running or done.
type Erasure struct {
	ID         int64      `json:"id,string"`
	WS         int64      `json:"-"`
	UserID     int64      `json:"user_id,string"`
	BySelf     bool       `json:"by_self"` // else an admin did it
	Total      int        `json:"total"`   // messages
	Done       int        `json:"done"`
	Error      *string    `json:"error"` // storage or internal: why the last try stopped, null while it runs
	Attempts   int        `json:"-"`
	NextAt     time.Time  `json:"next_at"` // when it tries again after an error
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// Footprint is what deleting an account would delete.
type Footprint struct {
	Messages int   `json:"messages"`
	Files    int   `json:"files"`
	Bytes    int64 `json:"bytes"`
	Webhooks int   `json:"webhooks"` // they made these; the URLs keep working
}

// MessageRef is a message to delete.
type MessageRef struct {
	ID, ChannelID int64
	ParentID      *int64
	ClientID      []byte
}

// OwnMessage is a message in the export of its writer.
type OwnMessage struct {
	ID        int64           `json:"id,string"`
	ChannelID int64           `json:"channel_id,string"`
	Channel   string          `json:"channel"`
	ThreadID  *int64          `json:"thread_id,string"`
	CreatedAt time.Time       `json:"created_at"`
	EditedAt  *time.Time      `json:"edited_at"`
	Body      string          `json:"body"`
	E2E       json.RawMessage `json:"e2e,omitempty"` // an encrypted message, as the server has it
}

// OwnFile is an uploaded file in the export of its uploader.
type OwnFile struct {
	StoredFile
	MessageID *int64
	Name      string
	CreatedAt time.Time
}

// OwnReaction is a reaction in the export of who gave it.
type OwnReaction struct {
	MessageID int64     `json:"message_id,string"`
	Emoji     string    `json:"emoji"`
	CreatedAt time.Time `json:"created_at"`
}

// OwnSession is a logged in device in the export of its user.
type OwnSession struct {
	Platform   string    `json:"platform"`
	DeviceName string    `json:"device_name"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// Export is a user's data copy.
type Export struct {
	UserID, WS  int64
	State       string // preparing, ready or failed
	File        string
	Size        int64
	Attempts    int
	RequestedAt time.Time
	ExpiresAt   *time.Time
}

// Report is what a member told the admins about a message or a person.
type Report struct {
	ID          int64      `json:"id,string"`
	WS          int64      `json:"-"`
	UserID      int64      `json:"user_id,string"`     // who it is about
	ReporterID  *int64     `json:"reporter_id,string"` // null when their account is deleted
	MessageID   *int64     `json:"message_id,string"`  // null for a report about the person
	Reason      string     `json:"reason"`
	Note        string     `json:"note"`
	Text        string     `json:"text"`   // the message when it was reported
	Sealed      bool       `json:"sealed"` // the message is encrypted: the server cannot check text
	Files       int        `json:"files"`
	CreatedAt   time.Time  `json:"created_at"`
	ClosedAt    *time.Time `json:"closed_at"`
	ClosedBy    *int64     `json:"closed_by,string"`
	ChannelKind *string    `json:"channel_kind"`
	ChannelName *string    `json:"channel_name"`    // null for a dm
	Deleted     bool       `json:"message_deleted"` // the message is gone from the channel
}
