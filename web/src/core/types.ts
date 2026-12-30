// Types of the server API. The contract is PROTOCOL.md in chat-backend. Every id is a string.

import type { CallEvent } from './call'

export type Role = 'admin' | 'member'
export type Status = 'online' | 'away' | 'offline'
export type NotifyLevel = 'all' | 'mentions' | 'none'

// do not disturb; until null lasts until it is turned off, a past until means it is over.
// mode '' is plain, any other comes from the Pro module ('focus')
export interface DND {
  since: string
  until: string | null
  mode: string
}

export interface User {
  id: string
  email: string
  display_name: string
  nick: string | null // mention handle; null for the bot and older accounts
  title: string | null
  role: Role
  dnd: DND | null
  deactivated: boolean
  deleted?: boolean // the account is gone; only the id and a fixed name are left
  avatar_url: string | null
  key: PublicKey | null // the newest key pair; messages to them are sealed to it
  bot?: boolean // budgie, which posts reminders; its dm is read only
}

export interface PublicKey {
  kid: string
  box: string
  sign: string
}

export interface Limits {
  'upload.max_file_mb': number
  'upload.max_files_per_message': number
  'upload.image_max_px': number
  'avatar.max_kb': number
  'avatar.max_px': number
  'message.max_chars'?: number // the server's default when missing, see maxChars
  'dm.max_members': number
}

export interface Me extends User {
  limits: Limits
  workspace: { uid: string; name: string }
  license: License | null
  pro_build: boolean // the server binary has the Pro module
  privacy?: boolean // the server has deletion, export and reports; missing before 0.2.0
}

// A Pro license as the server checked it. on is false after grace_until.
export interface License {
  customer: string
  plan: string
  features: string[]
  expires_at: string
  grace_until: string
  on: boolean
}

export interface Channel {
  id: string
  kind: 'public' | 'private' | 'dm'
  name: string | null // null for dms
  member_ids?: string[] // dms only, you included
  last_seq: number
  last_read_seq: number
  notify_level: NotifyLevel
  muted: boolean
  archived: boolean
  encrypted: boolean // a dm whose messages must be encrypted
  created_by: string // with admins, who may remove members
  mention_count: number
  thread_unread: number
  thread_mention_count: number
}

export interface PublicChannel {
  id: string
  name: string
  joined: boolean
}

export interface FileInfo {
  id: string
  name: string
  mime: string
  size: number
}

export interface Reaction {
  emoji: string
  user_ids: string[]
}

// An encrypted message, v6: see crypto.ts.
export interface Envelope {
  v: 6
  kid: string // the sender's
  nonce: string
  ct: string
  kc: string // commits to the message key
  keys: { user_id: string; kid: string; enc: string }[] // the key sealed to each recipient
  sig: string
}

// The markdown tree parse() in markdown.ts builds from a body.
export type Inline =
  | { t: 'text' | 'code' | 'mention'; v: string }
  | { t: 'br' }
  | { t: 'b' | 'i' | 's'; c: Inline[] }
  | { t: 'a'; href: string; c: Inline[] }

export type Block =
  | { t: 'p'; c: Inline[] }
  | { t: 'pre'; lang?: string; v: string }
  | { t: 'quote' | 'ul' | 'li'; c: Block[] }
  | { t: 'ol'; start?: number; c: Block[] }

// A line the server writes when a call starts and ends; see call-line.ts.
export interface CallLine {
  event: 'started' | 'ended'
  by: string
  seconds?: number
  people?: number
  missed?: boolean // only on the end of a dm of two nobody answered
}

export interface Message {
  id: string
  channel_id: string
  user_id: string
  parent_id: string | null // thread root, null for top level messages
  // a reply's root: who wrote it and its client_id, as the server says; a signature covers them
  parent_user_id?: string
  parent_client_id?: string
  seq: number | null // null for thread replies
  client_id: string
  body: string
  edited_at: string | null
  deleted: boolean
  created_at: string
  reply_count: number
  last_reply_at: string | null
  reactions: Reaction[]
  files: FileInfo[]
  e2e: Envelope | null // an encrypted dm message; body is then ''
  ref_id?: string // a budgie reminder: the message it is about
  call?: CallLine
}

export interface Reminder {
  id: string
  message_id: string
  remind_at: string
  state: 'pending' | 'sent' | 'done'
  sent_at: string | null
  done_at: string | null
  created_at: string
}

// GET /messages/{id}: channel is null when you read it without being in it
export interface MessageInfo {
  message: Message
  channel: Channel | null
  sender_name: string
}

// What a deletion would take, from POST /me/verify.
export interface Footprint {
  messages: number
  files: number
  bytes: number
  webhooks: number // they made these; the URLs keep working
  only_admin: boolean
}

// A deleted account whose messages and files go in the background.
export interface Erasure {
  id: string
  user_id: string
  by_self: boolean
  total: number
  done: number
  error: 'storage' | 'internal' | null
  next_at: string
  created_at: string
  finished_at: string | null
}

export interface DataExport {
  state: 'none' | 'preparing' | 'ready' | 'failed'
  size: number
  requested_at: string | null
  expires_at: string | null
}

export type ReportReason = 'spam' | 'harassment' | 'violence_sexual' | 'other'

export interface Report {
  id: string
  user_id: string
  reporter_id: string | null
  message_id: string | null // null: about the person
  reason: ReportReason
  note: string
  text: string
  sealed: boolean // the text came from the reporter's app, the server could not check it
  files: number
  created_at: string
  closed_at: string | null
  closed_by: string | null
  channel_kind: Channel['kind'] | null
  channel_name: string | null
  message_deleted: boolean
}

export interface Setting {
  key: string
  value: number | string
  default: number | string
  min?: number
  max?: number
  secret?: boolean // value is always "", set says whether one is saved
  set?: boolean
  last4?: string // the end of a saved key, to tell which one it is
}

export type SyncPage =
  { reset: true; rev: number } | { changes: { rev: number; message: Message }[]; has_more: boolean }

export type ServerEvent =
  | CallEvent
  | { type: 'hello'; user_id: string }
  | { type: 'message.new' | 'message.updated'; rev: number; message: Message; notify: boolean }
  | { type: 'read'; channel_id: string; last_read_seq: number }
  | { type: 'read'; root_id: string; last_read_id: string }
  | { type: 'channel.updated'; channel_id: string }
  | { type: 'member.joined' | 'member.left'; channel_id: string; user_id: string }
  | { type: 'user.updated'; user: User }
  | { type: 'presence'; user_id: string; status: Status }
  | { type: 'presence_list'; statuses: Record<string, Status> }
  | { type: 'typing'; channel_id: string; root_id?: string; user_id: string }
  | { type: 'license.updated' }
  | { type: 'dnd.digest'; count: number; notify: boolean }

export interface Device {
  platform: 'web' | 'ios' | 'android' | 'macos'
  name: string // up to 100 characters
}

export interface Kdf {
  alg: string
  ops: number
  mem: number
}

// A key pair as the server keeps it, base64: public keys and the sealed secret keys.
export interface NewKey {
  box: string
  sign: string
  locked: string
  recovery_locked: string
}

// What a request that sets a password carries.
export interface PasswordFields {
  auth_key: string
  salt: string
  key: NewKey
}

// token is left out for the web, which gets a cookie.
export interface LoginResult {
  token?: string
  user: User
}

export interface KeyRecord extends PublicKey {
  locked: string | null
  recovery_locked?: string | null
  created_at?: string
}

export interface MessagePage {
  messages: Message[]
  has_more: boolean
}

export interface ThreadPage {
  root: Message
  replies: Message[]
  has_more: boolean
}

export interface Invite {
  id: string
  role: Role
  email: string | null
  created_by: string
  expires_at: string
}

export interface InviteCreated {
  token: string
  role: Role
  email: string | null
  expires_at: string
}

export interface ResetLink {
  token: string
  expires_at: string
}

// GET /admin/push: whether pushes go through Budgie Cloud, and how far the month is
export interface PushStatus {
  relay: boolean
  key_set?: boolean
  usage?: { plan: string; month: string; used: number; limit: number }
}

export interface StorageUse {
  storage: string
  files: number
  bytes: number
}
