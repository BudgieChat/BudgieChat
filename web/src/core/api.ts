// The server's REST api, one method per endpoint. PROTOCOL.md in chat-backend has the rules.
import type { FetchLike } from './adapters'
import type {
  Channel,
  DataExport,
  Device,
  DND,
  Erasure,
  FileInfo,
  Footprint,
  Invite,
  InviteCreated,
  KeyRecord,
  Kdf,
  License,
  LoginResult,
  Me,
  Message,
  MessageInfo,
  MessagePage,
  PublicChannel,
  PasswordFields,
  PushStatus,
  Reminder,
  Report,
  ReportReason,
  ResetLink,
  Role,
  Setting,
  StorageUse,
  SyncPage,
  ThreadPage,
  User,
} from './types'
import type { CallInfo } from './call'
import type { Envelope } from './types'

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly retryAfter = 0, // seconds, when the server says
  ) {
    super(message)
  }
}

// errorText turns anything thrown by a call into a line to show.
export function errorText(e: unknown): string {
  // a 404 with its own code (a used invite, a used reset link) says why itself
  if (e instanceof ApiError && e.code === 'not_found') {
    return 'Not found. It was deleted, or you cannot see it.'
  }

  if (e instanceof ApiError) return e.message.replace(/^./, (c) => c.toUpperCase())

  // fetch throws a TypeError when the network fails
  if (e instanceof TypeError) return 'Cannot reach the server. Check your connection and try again.'

  return String(e)
}

const enc = encodeURIComponent

function query(params: Record<string, string | number | undefined>): string {
  const parts = Object.entries(params)
    .filter(([, v]) => v !== undefined)
    .map(([k, v]) => `${k}=${enc(String(v))}`)

  return parts.length ? '?' + parts.join('&') : ''
}

export interface ApiOptions {
  server: string
  token: string | null
  device: Device
  fetch?: FetchLike
  form: (file: { name: string; mime: string; data: unknown }) => unknown
  onUnauthorized?: () => void
}

export class Api {
  token: string | null
  readonly server: string
  readonly device: Device
  private fetch: FetchLike
  private form: ApiOptions['form']
  private onUnauthorized?: () => void
  // mutating JSON requests still running, so a double click sends one
  private inFlight = new Map<string, Promise<unknown>>()

  constructor(o: ApiOptions) {
    this.server = o.server
    this.token = o.token
    this.device = o.device
    this.fetch = o.fetch ?? ((url, init) => (globalThis as any).fetch(url, init))
    this.form = o.form
    this.onUnauthorized = o.onUnauthorized
  }

  private headers(): Record<string, string> {
    return this.token ? { Authorization: `Bearer ${this.token}` } : {}
  }

  // Calls /api + path. JSON goes as JSON; multipart comes from the platform's form.
  async request<T = void>(method: string, path: string, body?: unknown): Promise<T> {
    const init: { method: string; headers: Record<string, string>; body?: unknown } = {
      method,
      headers: this.headers(),
    }

    if (body !== undefined) {
      init.body = JSON.stringify(body)
      init.headers['Content-Type'] = 'application/json'
    }

    if (method === 'GET' || method === 'HEAD') return this.exchange<T>(path, init)

    // the same call while one is running gets that one's answer
    const key = JSON.stringify([method, path, init.body, this.token])
    const running = this.inFlight.get(key)

    if (running) return running as Promise<T>

    const p = this.exchange<T>(path, init).finally(() => this.inFlight.delete(key))

    this.inFlight.set(key, p)

    return p
  }

  private async exchange<T>(
    path: string,
    init: { method: string; headers?: Record<string, string>; body?: unknown },
  ): Promise<T> {
    const res = await this.fetch(this.server + '/api' + path, init)

    if (res.status === 204) return undefined as T

    const data = await res.json().catch(() => null)

    if (res.ok) {
      // a captive portal answers 200 with a page of its own
      if (data === null)
        throw new ApiError(
          res.status,
          'bad_answer',
          'The server sent an answer this app cannot read.',
        )

      return data
    }

    // the session ended somewhere else (logout, deactivate, password reset);
    // GET /me is how an app checks for a session, so it handles 401 itself
    if (data?.error === 'unauthorized' && path !== '/me') this.onUnauthorized?.()

    throw new ApiError(
      res.status,
      data?.error ?? 'internal',
      data?.message ?? res.statusText,
      Number(res.headers.get('Retry-After')) || 0,
    )
  }

  private upload<T>(method: string, path: string, file: Parameters<ApiOptions['form']>[0]) {
    return this.exchange<T>(path, { method, headers: this.headers(), body: this.form(file) })
  }

  // --- urls: avatar_url and file urls come without the server ---

  absoluteUrl(path: string): string {
    return this.server + path
  }

  fileURL(id: string): string {
    return `${this.server}/api/files/${enc(id)}`
  }

  // What an image view or a download needs: an app sends its token.
  fileRequest(id: string): { uri: string; headers: Record<string, string> } {
    return { uri: this.fileURL(id), headers: this.headers() }
  }

  async fileBytes(id: string): Promise<Uint8Array | null> {
    const res = await this.fetch(this.fileURL(id), { method: 'GET', headers: this.headers() })

    return res.ok ? new Uint8Array(await res.arrayBuffer()) : null
  }

  // --- auth ---

  setupNeeded = () => this.request<{ needed: boolean }>('GET', '/setup')
  prelogin = (email: string) =>
    this.request<{ salt: string; kdf: Kdf }>('POST', '/prelogin', { email })
  login = (email: string, auth_key: string) =>
    this.request<LoginResult>('POST', '/login', { email, auth_key, device: this.device })
  setup = (
    b: {
      workspace_name: string
      email: string
      display_name: string
      nick: string
      setup_code: string
    } & PasswordFields,
  ) => this.request<LoginResult>('POST', '/setup', { ...b, device: this.device })
  acceptInvite = (
    token: string,
    b: { email: string; display_name: string; nick: string } & PasswordFields,
  ) =>
    this.request<LoginResult>('POST', `/invites/${enc(token)}/accept`, {
      ...b,
      device: this.device,
    })
  // the key of a reset link, for the recovery code; it does not use the link
  resetKey = (token: string) =>
    this.request<{ key: KeyRecord | null }>('GET', `/reset/${enc(token)}`)
  reset = (token: string, b: PasswordFields) =>
    this.request<LoginResult>('POST', `/reset/${enc(token)}`, { ...b, device: this.device })
  logout = () => this.request('POST', '/logout')

  // --- invites (admin) ---

  createInvite = (b: { role?: Role; email?: string }) =>
    this.request<InviteCreated>('POST', '/invites', b)
  invites = () => this.request<{ invites: Invite[] }>('GET', '/invites')
  deleteInvite = (id: string) => this.request('DELETE', `/invites/${enc(id)}`)

  // --- me ---

  me = () => this.request<Me>('GET', '/me')
  patchMe = (b: {
    display_name?: string
    nick?: string
    title?: string | null
    dnd?: Omit<DND, 'since'> | null
  }) => this.request<Me>('PATCH', '/me', b)
  putPushToken = (token: string | null) => this.request('PUT', '/me/push-token', { token })
  putAvatar = (file: Parameters<ApiOptions['form']>[0]) =>
    this.upload<Me>('PUT', '/me/avatar', file)
  deleteAvatar = () => this.request<Me>('DELETE', '/me/avatar')
  myKeys = (auth_key: string) =>
    this.request<{ key: KeyRecord | null; has_recovery: boolean }>('POST', '/me/keys', {
      auth_key,
    })
  setRecovery = (b: { auth_key: string; kid: string; recovery_locked: string }) =>
    this.request('PUT', '/me/recovery', b)
  changePassword = (b: {
    old_auth_key: string
    auth_key: string
    salt: string
    kid: string
    locked: string
  }) => this.request('POST', '/me/password', b)

  // --- deletion and export: auth_key proves the password again ---

  // the password and what would go; user_id is for admins, about someone else
  verify = (auth_key: string, user_id?: string) =>
    this.request<Footprint>('POST', '/me/verify', { auth_key, user_id })
  deleteMe = (auth_key: string) => this.request<{ erasure: Erasure }>('DELETE', '/me', { auth_key })
  deleteUser = (id: string, auth_key: string, email: string) =>
    this.request<{ erasure: Erasure }>('DELETE', `/users/${enc(id)}`, { auth_key, email })
  erasures = () => this.request<{ erasures: Erasure[] }>('GET', '/admin/erasures')
  retryErasure = (id: string) => this.request('POST', `/admin/erasures/${enc(id)}/retry`)
  startExport = (auth_key: string) => this.request<DataExport>('POST', '/me/export', { auth_key })
  exportStatus = () => this.request<DataExport>('GET', '/me/export')

  // --- reports ---

  // text is what this app shows of an encrypted message, which the server cannot read
  reportMessage = (id: string, b: { reason: ReportReason; note: string; text?: string }) =>
    this.request<{ created: boolean }>('POST', `/messages/${enc(id)}/report`, b)
  reportUser = (id: string, b: { reason: ReportReason; note: string }) =>
    this.request<{ created: boolean }>('POST', `/users/${enc(id)}/report`, b)
  reports = (state: 'open' | 'closed' = 'open') =>
    this.request<{ reports: Report[] }>('GET', `/admin/reports${query({ state })}`)
  closeReport = (id: string) => this.request('POST', `/admin/reports/${enc(id)}/close`)
  deleteReported = (id: string) => this.request('DELETE', `/admin/reports/${enc(id)}/message`)

  // --- users ---

  users = () => this.request<{ users: User[] }>('GET', '/users')
  resetLink = (id: string) => this.request<ResetLink>('POST', `/users/${enc(id)}/reset-link`)
  deactivate = (id: string) => this.request('POST', `/users/${enc(id)}/deactivate`)

  // --- channels ---

  channels = () => this.request<{ channels: Channel[] }>('GET', '/channels')
  browse = () => this.request<{ channels: PublicChannel[] }>('GET', '/channels/browse')
  createChannel = (name: string, kind: 'public' | 'private' = 'public') =>
    this.request<Channel>('POST', '/channels', { name, kind })
  join = (id: string) => this.request<Channel>('POST', `/channels/${enc(id)}/join`)
  leave = (id: string) => this.request('POST', `/channels/${enc(id)}/leave`)
  members = (id: string) =>
    this.request<{ user_ids: string[] }>('GET', `/channels/${enc(id)}/members`)
  addMember = (id: string, user_id: string) =>
    this.request('POST', `/channels/${enc(id)}/members`, { user_id })
  removeMember = (id: string, userId: string) =>
    this.request('DELETE', `/channels/${enc(id)}/members/${enc(userId)}`)
  readChannel = (id: string, seq: number) =>
    this.request('POST', `/channels/${enc(id)}/read`, { seq })
  readThread = (rootId: string, message_id: string) =>
    this.request('POST', `/threads/${enc(rootId)}/read`, { message_id })
  prefs = (id: string, b: { notify_level?: Channel['notify_level']; muted?: boolean }) =>
    this.request<Channel>('PATCH', `/channels/${enc(id)}/prefs`, b)
  openDm = (user_ids: string[]) => this.request<Channel>('POST', '/dms', { user_ids })

  // --- messages ---

  sendMessage = (
    channelId: string,
    b: {
      client_id: string
      body: string
      parent_id?: string
      file_ids?: string[]
      urgent?: boolean
      e2e?: Envelope
    },
  ) => this.request<Message>('POST', `/channels/${enc(channelId)}/messages`, b)
  messages = (channelId: string, o: { before?: string; limit?: number } = {}) =>
    this.request<MessagePage>('GET', `/channels/${enc(channelId)}/messages${query(o)}`)
  message = (id: string) => this.request<MessageInfo>('GET', `/messages/${enc(id)}`)
  replies = (id: string, o: { after?: string; limit?: number } = {}) =>
    this.request<ThreadPage>('GET', `/messages/${enc(id)}/replies${query(o)}`)
  edit = (id: string, b: { body: string; e2e?: Envelope }) =>
    this.request<Message>('PATCH', `/messages/${enc(id)}`, b)
  deleteMessage = (id: string) => this.request('DELETE', `/messages/${enc(id)}`)
  react = (id: string, emoji: string) =>
    this.request('PUT', `/messages/${enc(id)}/reactions/${enc(emoji)}`)
  unreact = (id: string, emoji: string) =>
    this.request('DELETE', `/messages/${enc(id)}/reactions/${enc(emoji)}`)
  search = (q: string, before?: string) =>
    this.request<MessagePage>('GET', `/search${query({ q, before })}`)

  // --- reminders ---

  createReminder = (message_id: string, remind_at: string) =>
    this.request<Reminder>('POST', '/reminders', { message_id, remind_at })
  reminders = (state: 'open' | 'done' = 'open') =>
    this.request<{ reminders: Reminder[] }>('GET', `/reminders${query({ state })}`)
  reminderDone = (id: string) => this.request('POST', `/reminders/${enc(id)}/done`)
  deleteReminder = (id: string) => this.request('DELETE', `/reminders/${enc(id)}`)

  // --- files, sync, calls ---

  uploadFile = (file: Parameters<ApiOptions['form']>[0]) =>
    this.upload<FileInfo>('POST', '/files', file)
  sync = (since: number, limit = 500) =>
    this.request<SyncPage>('GET', `/sync${query({ since, limit })}`)
  calls = () => this.request<{ enabled: boolean; calls: CallInfo[] }>('GET', '/calls')

  // --- admin ---

  settings = () => this.request<{ settings: Setting[] }>('GET', '/admin/settings')
  patchSettings = (b: Record<string, number | string>) =>
    this.request<{ settings: Setting[] }>('PATCH', '/admin/settings', b)
  testMail = () => this.request<{ to: string }>('POST', '/admin/mail/test')
  storageUse = () => this.request<{ use: StorageUse[] }>('GET', '/admin/storage')
  pushStatus = () => this.request<PushStatus>('GET', '/admin/push')
  testStorage = () => this.request('POST', '/admin/storage/test')
  putLicense = (license: string) =>
    this.request<{ license: License | null }>('PUT', '/admin/license', { license })
}
