// Package model holds the data the store reads and writes, shaped as clients see it.
// It is outside internal/ so a store from another module can use it.
package model

import (
	"encoding/json"
	"time"
)

// User is what clients see.
type User struct {
	ID          int64      `json:"id,string"`
	WorkspaceID int64      `json:"-"`
	Email       string     `json:"email"`
	DisplayName string     `json:"display_name"`
	Role        string     `json:"role"`
	DNDUntil    *time.Time `json:"dnd_until"`
	Deactivated bool       `json:"deactivated"`
	AvatarURL   *string    `json:"avatar_url"` // null: draw the initials. The url has the file id, so it never changes.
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

// Invite is a link that is not used yet.
type Invite struct {
	ID, WorkspaceID int64
	Role            string
	Email           *string // only this email can use it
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

	// unread top level messages are last_seq - last_read_seq; these are the rest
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
	CreatedBy int64
	Member    bool
}

// Message is what clients get.
type Message struct {
	ID        int64      `json:"id,string"`
	ChannelID int64      `json:"channel_id,string"`
	UserID    int64      `json:"user_id,string"`
	ParentID  *int64     `json:"parent_id,string"` // thread root, null for top level messages
	Seq       *int64     `json:"seq"`              // null for thread replies
	ClientID  string     `json:"client_id"`
	Body      string     `json:"body"` // raw markdown, empty when deleted
	EditedAt  *time.Time `json:"edited_at"`
	Deleted   bool       `json:"deleted"`
	CreatedAt time.Time  `json:"created_at"`

	// thread meta lives in the threads table; a reply does not touch its root row
	ReplyCount  int        `json:"reply_count"`
	LastReplyAt *time.Time `json:"last_reply_at"`

	// [{"emoji": "👍", "user_ids": ["1", "8"]}], in the order they were first used
	Reactions json.RawMessage `json:"reactions"`
	// [{"id": "3", "name": "a.png", "mime": "image/png", "size": 1200}]
	Files json.RawMessage `json:"files"`

	Rendered json.RawMessage `json:"rendered"` // markdown tree, made when read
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
}

// Recipient is one member of the channel, as the message finds them.
type Recipient struct {
	UserID      int64
	Deactivated bool
	Muted       bool
	DNDUntil    *time.Time
	NotifyLevel string // all, mentions or none
	Follows     bool   // follows the thread of a reply
	Mentioned   bool   // has a mention row: @them, @channel, or @here while online
}

// JobKey is one push job: a user and a channel, or a thread when RootID is set.
type JobKey struct{ UserID, ChannelID, RootID int64 }

// Job is a pending notification to add or bump.
type Job struct {
	UserID, ChannelID, RootID, MessageID int64
	RunAt                                time.Time
}

// DueJob is a job whose time came, with what the worker needs to decide and push.
type DueJob struct {
	UserID, ChannelID, RootID, MessageID int64
	Count                                int
	CreatedAt                            time.Time
	WS                                   int64
	Read, Deleted, Deactivated           bool
	DNDUntil                             *time.Time
	DM                                   bool
	ChannelName, SenderName, Body        string
}

// Token is the push token of one mobile session.
type Token struct {
	SessionID int64
	Platform  string // ios or android
	Value     string
}
