// App state and the calls that change it. Screens read the store and call these
// methods; the socket feeds server events in through the same methods.
import { ApiError, errorText, type Api } from './api'
import type { UploadFile } from './adapters'
import { lineIsNews } from './call-line'
import { dndNow, type DndNow } from './dnd'
import { EDIT_CLOSED, emptyE2e, type E2e, type E2eState, type Plain, type SealedFile } from './e2e'
import { formatTime } from './format'
import { canWrite } from './selectors'
import {
  belongs,
  cmpId,
  sameRoot,
  trimPage,
  underRoot,
  upsertReply,
  upsertTop,
  type Page,
  type Thread,
} from './list'
import { hoursFromNow, tomorrowAt9 } from './remind'
import type { Store } from './store'
import type { CallInfo, StreamLike } from './call'
import type { Channel, DND, Envelope, FileInfo, Me, Message, Status, User } from './types'

export interface Pending {
  client_id: string
  channel_id: string
  parent_id: string | null
  parent_user_id?: string // the root's, signed with an encrypted reply
  parent_client_id?: string
  body: string
  file_ids: string[]
  file_names: string[]
  sealed: SealedFile[] // the files' real names and keys, for an encrypted message
  encrypt: boolean // written to be encrypted: it never goes out in plain text
  error: string | null // null while it is being sent
  urgent?: boolean // notify anyway: it goes through the members' do not disturb
}

export interface CallState {
  enabled: boolean
  status: 'idle' | 'joining' | 'connecting' | 'connected' | 'reconnecting'
  channel: string | undefined
  muted: boolean
  sharing: boolean
  error: string
  calls: Record<string, CallInfo>
  speaking: string[]
  dismissed: string[] // dm calls that don't ring: waved away, or I was in them
  last: string | undefined // the call to join again after it ended
  screenHidden: boolean // the screen I watch is closed; the card keeps a small picture
  voices: StreamLike[]
  screen: StreamLike | null
}

// Everything is replaced, never changed in place.
export interface AppState {
  me: Me | null
  users: Record<string, User> // everyone, deactivated people too
  channels: Record<string, Channel> // the channels I am in
  presence: Record<string, Status> // missing means offline
  ready: boolean // the first sync is done
  online: boolean // the socket is open and synced
  parked: boolean // the server closed this socket for a newer one; it waits to be used
  focused: boolean
  view: { channel_id?: string; root_id?: string } // what is on screen
  pages: Record<string, Page> // channel id -> newest messages
  threads: Record<string, Thread> // root id -> thread
  pending: Record<string, Pending[]> // view key -> my unsent messages
  typing: Record<string, string[]> // view key -> user ids
  members: Record<string, string[]> // channel id -> user ids
  digest: { count: number; until: number } // what waited for this focus break
  e2e: E2eState
  call: CallState
}

export const emptyState = (): AppState => ({
  me: null,
  users: {},
  channels: {},
  presence: {},
  ready: false,
  online: false,
  parked: false,
  focused: true,
  view: {},
  pages: {},
  threads: {},
  pending: {},
  typing: {},
  members: {},
  digest: { count: 0, until: 0 },
  e2e: emptyE2e(),
  call: {
    enabled: false,
    status: 'idle',
    channel: undefined,
    muted: false,
    sharing: false,
    error: '',
    calls: {},
    speaking: [],
    dismissed: [],
    last: undefined,
    screenHidden: false,
    voices: [],
    screen: null,
  },
})

// viewKey names a channel or a thread; notifications use the same values as tags.
export function viewKey(channelId: string, rootId?: string | null): string {
  return rootId ? `t:${rootId}` : `c:${channelId}`
}

const without = <T>(map: Record<string, T>, key: string): Record<string, T> => {
  const { [key]: _, ...rest } = map

  return rest
}

export interface DndTime {
  label: string
  at: () => Date | null // null lasts until it is turned off; worked out on the click
}

const hours = (h: number): DndTime => ({
  label: h === 1 ? '1 hour' : `${h} hours`,
  at: () => hoursFromNow(h),
})
const UNTIL_OFF: DndTime = { label: 'Until I turn it off', at: () => null }

export const PLAIN_TIMES: DndTime[] = [
  hours(1),
  hours(4),
  { label: 'Until tomorrow 9:00', at: () => tomorrowAt9() },
  { label: '1 week', at: () => hoursFromNow(24 * 7) },
  UNTIL_OFF,
]
export const FOCUS_TIMES: DndTime[] = [hours(1), hours(2), hours(4), UNTIL_OFF]

export const whenText = (d: Date) => formatTime(d.toISOString())

export const URGENT_GAP = 5 * 60_000

// a second keys_changed in a row: the server's keys and people do not agree, no loop
const KEYS_MOVING = 'Could not send: the keys in this conversation keep changing. Try again.'

export interface StateOptions {
  api: Api
  store: Store<AppState>
  e2e: E2e
  randomBytes: (n: number) => Uint8Array
  onAccountMismatch?: () => void
  saveDrafts?: (drafts: Record<string, string>) => void
}

export class State {
  private api: Api
  private store: Store<AppState>
  private e2e: E2e
  private o: StateOptions
  private refreshTimer: ReturnType<typeof setTimeout> | undefined
  private typingTimers = new Map<string, ReturnType<typeof setTimeout>>()
  private threadRead = new Map<string, string>() // root id -> last reply id sent
  private buffers = new Map<string, Set<Message[]>>() // view key -> messages that came while it loads
  private puts = 0 // putMessage calls so far
  private writes = 0 // my sends and edits on their way
  private putAt = new Map<string, number>() // message id -> its last put, while writes run
  private notified = new Map<string, number>() // notify anyway: channel id -> when
  private drafts: Record<string, string> = {}
  private secretDrafts: Record<string, string> = {}
  private draftTimer: ReturnType<typeof setTimeout> | undefined

  constructor(o: StateOptions) {
    this.o = o
    this.api = o.api
    this.store = o.store
    this.e2e = o.e2e
  }

  private get s() {
    return this.store.get()
  }

  // --- people and channels ---

  async loadMe() {
    const me = await this.api.me()

    // the uid names this account's storage; a server should not pick another path
    if (!/^[0-9a-f]{32}$/.test(me.workspace?.uid ?? '')) throw new Error('bad workspace uid')

    if (this.s.me && this.s.me.id !== me.id) {
      this.o.onAccountMismatch?.()

      return
    }

    this.store.set({ me })
  }

  setMe(me: Me) {
    this.store.set({ me })
    this.putUser(me)
  }

  putUser(u: User) {
    const { users, me } = this.s
    // a Me carries more than a user: limits and the rest stay
    const user: User = {
      id: u.id,
      email: u.email,
      display_name: u.display_name,
      nick: u.nick ?? null,
      title: u.title ?? null,
      role: u.role,
      dnd: u.dnd,
      deactivated: u.deactivated,
      avatar_url: u.avatar_url,
      key: u.key,
      ...(u.bot && { bot: u.bot }),
      ...(u.deleted && { deleted: u.deleted }),
    }

    this.store.set({
      users: { ...users, [u.id]: user },
      ...(u.id === me?.id && { me: { ...me, ...user } }),
    })
  }

  async loadUsers() {
    const res = await this.api.users()

    this.store.set({ users: Object.fromEntries(res.users.map((u) => [u.id, u])) })
  }

  async loadChannels() {
    const res = await this.api.channels()

    this.store.set({ channels: Object.fromEntries(res.channels.map((c) => [c.id, c])) })
    this.dropLeft()
  }

  // leftChannel: I left, or was removed
  leftChannel(id: string) {
    this.store.set({ channels: without(this.s.channels, id) })
    this.dropLeft()
  }

  // dropLeft drops what was loaded as a member of a channel I am not in now: it missed
  // the events since, so a rejoin loads it again
  private dropLeft() {
    const { channels, pages, threads } = this.s
    const gone = (id: string, live: boolean) => live && !channels[id]
    const keepPages = Object.entries(pages).filter(([id, p]) => !gone(id, p.live))
    const keepThreads = Object.entries(threads).filter(([, t]) => !gone(t.root.channel_id, t.live))

    if (
      keepPages.length < Object.keys(pages).length ||
      keepThreads.length < Object.keys(threads).length
    ) {
      this.store.set({
        pages: Object.fromEntries(keepPages),
        threads: Object.fromEntries(keepThreads),
      })
    }
  }

  putChannel(ch: Channel) {
    this.store.set({ channels: { ...this.s.channels, [ch.id]: ch } })
  }

  private patchChannel(id: string, patch: Partial<Channel>) {
    const ch = this.s.channels[id]

    if (ch) this.putChannel({ ...ch, ...patch })
  }

  // ponytail: refetches the whole channel list after events from others; count mentions
  // and thread unreads locally if lists get long
  refreshChannels() {
    clearTimeout(this.refreshTimer)
    this.refreshTimer = setTimeout(() => void this.loadChannels().catch(() => {}), 1000)
  }

  async browse() {
    return (await this.api.browse()).channels
  }

  async joinChannel(id: string) {
    const ch = await this.api.join(id)

    this.putChannel(ch)

    return ch
  }

  async leaveChannel(id: string) {
    await this.api.leave(id)
    this.leftChannel(id)
  }

  async createChannel(name: string, kind: 'public' | 'private' = 'public') {
    const ch = await this.api.createChannel(name, kind)

    this.putChannel(ch)

    return ch
  }

  // openDm opens a dm with these people; nobody is notes to yourself. The members
  // are the ones picked, which never change after this.
  async openDm(userIds: string[]) {
    const me = this.s.me!.id
    const ch = await this.api.openDm(userIds.length ? userIds : [me])

    this.e2e.picked(ch, userIds)
    this.putChannel(ch)

    return ch
  }

  async setPrefs(id: string, prefs: Parameters<Api['prefs']>[1]) {
    const ch = await this.api.prefs(id, prefs)

    this.putChannel(ch)

    return ch
  }

  async loadMembers(id: string) {
    const { user_ids } = await this.api.members(id)

    this.setMembers(id, user_ids)

    return user_ids
  }

  setMembers(id: string, ids: string[]) {
    this.store.set({ members: { ...this.s.members, [id]: ids } })
  }

  async addMember(id: string, userId: string) {
    await this.api.addMember(id, userId)
  }

  async removeMember(id: string, userId: string) {
    await this.api.removeMember(id, userId)
  }

  // --- my profile ---

  // only the fields given change; title null clears it
  async updateProfile(p: { display_name?: string; nick?: string; title?: string | null }) {
    this.setMe(await this.api.patchMe(p))
  }

  async setAvatar(file: Pick<UploadFile, 'name' | 'mime' | 'data'>) {
    this.setMe(await this.api.putAvatar(file))
  }

  async removeAvatar() {
    this.setMe(await this.api.deleteAvatar())
  }

  // --- messages ---

  // openChannel loads the newest messages, unless a live copy is there. A copy loaded
  // as a non member missed the events, so it is loaded again.
  async openChannel(id: string) {
    const member = !!this.s.channels[id]

    if (member && this.s.pages[id]?.live) return

    const [res, came] = await this.loading(viewKey(id), () => this.api.messages(id, { limit: 50 }))
    let page: Page = {
      list: res.messages.filter((m) => belongs(m, id, null)),
      hasMore: res.has_more,
      live: member,
    }

    for (const m of came) if (m.parent_id === null) page = upsertTop(page, m)

    this.store.set({ pages: { ...this.s.pages, [id]: page } })
  }

  // loading runs a load of a channel or thread, and gives the messages that came for it
  // meanwhile: the answer may be older than they are
  private async loading<T>(key: string, load: () => Promise<T>): Promise<[T, Message[]]> {
    const came: Message[] = []
    const all = this.buffers.get(key) ?? new Set()

    all.add(came)
    this.buffers.set(key, all)

    try {
      return [await load(), came]
    } finally {
      all.delete(came)

      if (!all.size) this.buffers.delete(key)
    }
  }

  async loadOlder(id: string) {
    const page = this.s.pages[id]

    if (!page?.list.length) return

    const before = page.list[0].id
    const res = await this.api.messages(id, { limit: 50, before })
    const now = this.s.pages[id]

    // another load got there first, or the page was loaded again: this one would leave a hole
    if (now?.list[0]?.id !== before) return

    this.store.set({
      pages: {
        ...this.s.pages,
        [id]: {
          ...now,
          list: [...res.messages.filter((m) => belongs(m, id, null)), ...now.list],
          hasMore: res.has_more,
        },
      },
    })
  }

  // openThread loads a thread with all its replies, like openChannel.
  // ponytail: one request per 100 replies; page the panel if threads grow that long
  async openThread(rootId: string, channelId: string) {
    const member = !!this.s.channels[channelId]

    if (
      member &&
      this.s.threads[rootId]?.live &&
      this.s.threads[rootId].root.channel_id === channelId
    )
      return

    const [res, came] = await this.loading(viewKey('', rootId), async () => {
      let res = await this.api.replies(rootId, { limit: 100 })
      const first = res.root
      const replies = res.replies

      // each page goes on from the last one and names the same root; else it ends here
      while (res.has_more && replies.length) {
        const after = replies.at(-1)!.id

        res = await this.api.replies(rootId, { limit: 100, after })

        if (
          !sameRoot(first, res.root) ||
          !res.replies.length ||
          res.replies.some((m) => cmpId(m.id, after) <= 0)
        )
          break

        replies.push(...res.replies)
      }

      return { root: first, replies }
    })
    const root = (m: Message) => m.id === rootId && belongs(m, channelId, null)

    if (!root(res.root)) throw new Error('The server sent a message of another conversation.')

    let t: Thread = {
      root: res.root,
      replies: res.replies.filter((m) => belongs(m, channelId, rootId) && underRoot(res.root, m)),
      live: member,
    }

    for (const m of came)
      if (root(m)) t = sameRoot(t.root, m) ? { ...t, root: m } : t
      else if (belongs(m, channelId, rootId) && underRoot(t.root, m)) t = upsertReply(t, m)

    this.store.set({ threads: { ...this.s.threads, [rootId]: t } })
  }

  // clearMessages drops every loaded message, after a sync reset. Unsent messages stay.
  clearMessages() {
    this.store.set({ pages: {}, threads: {} })
  }

  // reopen loads the channel and thread on screen again.
  async reopen() {
    const { channel_id, root_id } = this.s.view

    if (!channel_id) return

    await this.openChannel(channel_id)

    if (root_id) await this.openThread(root_id, channel_id)
  }

  // putMessage is the one way a message gets into the state: from a send, an edit,
  // an event or a sync page.
  putMessage(m: Message) {
    const { pages, threads, channels, me, view } = this.s
    const patch: Partial<AppState> = {}
    let ch = channels[m.channel_id]
    const keys =
      m.parent_id === null ? [viewKey(m.channel_id), viewKey('', m.id)] : [viewKey('', m.parent_id)]

    for (const k of keys) for (const came of this.buffers.get(k) ?? []) came.push(m)

    this.puts++

    if (this.writes) this.putAt.set(m.id, this.puts)

    if (m.parent_id === null) {
      const page = pages[m.channel_id]

      if (page) {
        // a busy channel in the back does not grow without end; the one on screen keeps
        // more, so "load older" works
        // ponytail: 2000 on screen, virtualize the list if people scroll further back
        const cap = view.channel_id === m.channel_id ? 2000 : 50

        patch.pages = { ...pages, [m.channel_id]: trimPage(upsertTop(page, m), cap) }
      }

      const t = threads[m.id]

      if (t && t.root.channel_id === m.channel_id && sameRoot(t.root, m))
        patch.threads = { ...threads, [m.id]: { ...t, root: m } }

      if (ch) {
        const caughtUp = ch.last_read_seq >= ch.last_seq
        const read = m.call ? caughtUp && !lineIsNews(m.call, me?.id) : m.user_id === me?.id

        ch = {
          ...ch,
          last_seq: Math.max(ch.last_seq, m.seq!),
          last_read_seq: read ? Math.max(ch.last_read_seq, m.seq!) : ch.last_read_seq,
        }
      }
    } else {
      const t = threads[m.parent_id]

      // a thread is in one channel
      if (t?.root.channel_id === m.channel_id && underRoot(t.root, m))
        patch.threads = { ...threads, [m.parent_id]: upsertReply(t, m) }
    }

    if (ch && ch !== channels[m.channel_id]) patch.channels = { ...channels, [ch.id]: ch }

    this.store.set(patch)
    const key = viewKey(m.channel_id, m.parent_id)

    if (m.user_id === me?.id) this.dropPending(key, m.client_id)

    this.stopTyping(key, m.user_id)
  }

  private dropPending(key: string, clientId: string) {
    const list = this.s.pending[key]

    if (list?.some((p) => p.client_id === clientId)) {
      this.store.set({
        pending: { ...this.s.pending, [key]: list.filter((p) => p.client_id !== clientId) },
      })
    }
  }

  private setPending(p: Pending) {
    const key = viewKey(p.channel_id, p.parent_id)
    const list = this.s.pending[key] ?? []
    const i = list.findIndex((x) => x.client_id === p.client_id)
    const next = list.slice()

    if (i >= 0) next[i] = p
    else next.push(p)

    this.store.set({ pending: { ...this.s.pending, [key]: next } })
  }

  private uuid(): string {
    const b = this.o.randomBytes(16)

    b[6] = (b[6] & 0x0f) | 0x40
    b[8] = (b[8] & 0x3f) | 0x80
    const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')

    return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`
  }

  // send shows the message right away and sends it. A failed send stays on screen
  // with its error; retry sends it again with the same client_id, which is safe.
  send(
    channelId: string,
    parentId: string | null,
    body: string,
    files: { id: string; name: string; sealed?: SealedFile }[] = [],
    urgent = false,
  ) {
    const root = parentId ? this.s.threads[parentId]?.root : undefined
    const p: Pending = {
      client_id: this.uuid(),
      channel_id: channelId,
      parent_id: parentId,
      parent_user_id: root?.user_id,
      parent_client_id: root?.client_id,
      body,
      file_ids: files.map((f) => f.id),
      file_names: files.map((f) => f.sealed?.name ?? f.name),
      sealed: files.flatMap((f) => (f.sealed ? [f.sealed] : [])),
      encrypt: this.e2e.encrypts(this.s.channels[channelId]),
      error: null,
      urgent,
    }

    if (urgent) this.notified.set(channelId, Date.now())

    this.setPending(p)
    void this.post(p)
  }

  retry(p: Pending) {
    // written for a dm, it never goes out in plain text
    const again = {
      ...p,
      encrypt: p.encrypt || this.e2e.encrypts(this.s.channels[p.channel_id]),
      error: null,
    }

    this.setPending(again)
    void this.post(again)
  }

  discard(p: Pending) {
    this.dropPending(viewKey(p.channel_id, p.parent_id), p.client_id)
  }

  // urgentWait is how many minutes until this dm can notify anyway again, 0 when it can.
  urgentWait(channelId: string): number {
    const last = this.notified.get(channelId)
    const now = Date.now()

    return last && now - last < URGENT_GAP
      ? Math.min(5, Math.ceil((last + URGENT_GAP - now) / 60_000))
      : 0
  }

  // sealed is the request's text: the body, or in a dm the e2e envelope; a dm
  // never gets plain text. must: it was written for a dm. edit: the envelope it changes.
  private async sealed(
    ch: Channel | undefined,
    m: Pick<
      Message,
      'channel_id' | 'parent_id' | 'parent_user_id' | 'parent_client_id' | 'client_id' | 'user_id'
    >,
    plain: Plain,
    must: boolean,
    edit?: Envelope,
  ) {
    if (!must && !this.e2e.isDm(m.channel_id, ch)) return { body: plain.body }

    // a reply signs its root: without it the members could not check this one
    if (m.parent_id && !m.parent_user_id) throw new Error('Open the thread again, then send.')

    const w = {
      channel_id: m.channel_id,
      parent_id: m.parent_id,
      parent_sender: m.parent_user_id,
      parent_client: m.parent_client_id,
      client_id: m.client_id,
      sender_id: m.user_id,
    }

    return { body: '', e2e: await this.e2e.seal(m.channel_id, w, plain, edit) }
  }

  private async post(p: Pending, again = false): Promise<void> {
    const ch = this.s.channels[p.channel_id]
    // files went up before encryption turned on or off: plain ones would go with
    // an encrypted message, or blobs nobody can open with a plain one
    const sealedAll = p.sealed.length === p.file_ids.length

    if (p.file_ids.length && (this.e2e.encrypts(ch) ? !sealedAll : p.sealed.length > 0)) {
      this.setPending({
        ...p,
        error: 'Encryption changed since the files were uploaded. Attach them again.',
      })

      return
    }

    try {
      const text = await this.sealed(
        ch,
        { ...p, user_id: this.s.me!.id },
        { body: p.body, files: p.sealed },
        !!p.encrypt,
      )

      await this.written(() =>
        this.api.sendMessage(p.channel_id, {
          client_id: p.client_id,
          parent_id: p.parent_id ?? undefined,
          file_ids: p.file_ids,
          urgent: p.urgent || undefined,
          ...text,
        }),
      )
    } catch (e) {
      const moved = e instanceof ApiError && e.code === 'keys_changed'

      // people that do not load leave the error below, with its retry
      if (
        moved &&
        !again &&
        (await this.loadUsers().then(
          () => true,
          () => false,
        ))
      ) {
        return this.post(p, true)
      }

      this.stale(e)

      if (e instanceof ApiError && e.code === 'urgent_too_soon') {
        const minutes = Math.ceil(e.retryAfter / 60) || 5

        this.setPending({
          ...p,
          urgent: false, // a retry goes without it
          error: `You can notify anyway again in ${minutes === 1 ? '1 minute' : `${minutes} minutes`}. A retry sends it without a notification.`,
        })

        return
      }

      this.setPending({ ...p, error: moved && again ? KEYS_MOVING : errorText(e) })
    }
  }

  // editMessage sends the new text. In a dm the files go along as they were
  // opened, and only to the people and keys the message went to.
  async editMessage(m: Message, body: string, again = false): Promise<void> {
    const ch = this.s.channels[m.channel_id]
    const dm = this.e2e.isDm(m.channel_id, ch)

    try {
      const was = dm ? this.e2e.plainOf(m) : { body }

      if (dm && (typeof was !== 'object' || !m.e2e)) throw new Error(EDIT_CLOSED)

      const files = typeof was === 'object' ? (was.files ?? []) : []
      const text = await this.sealed(ch, m, { body, files }, dm, m.e2e ?? undefined)

      await this.written(() => this.api.edit(m.id, text))
    } catch (e) {
      const moved = e instanceof ApiError && e.code === 'keys_changed'

      if (moved && !again) {
        await this.loadUsers()

        return this.editMessage(m, body, true)
      }

      this.stale(e)
      throw moved && again ? new Error(KEYS_MOVING) : e
    }
  }

  // written puts the answer to a send or an edit, unless an event put the message while
  // the request ran: that event is newer (a reaction, or the write's own event)
  private async written(write: () => Promise<Message>) {
    const at = this.puts

    this.writes++

    try {
      const m = await write()

      if (!((this.putAt.get(m.id) ?? 0) > at)) this.putMessage(m)
    } finally {
      if (!--this.writes) this.putAt.clear()
    }
  }

  // stale: the dm changed and this client did not hear it; read me
  // again, so the composer shows what it can do now
  private stale(e: unknown) {
    if (e instanceof ApiError && e.code === 'dm_encrypted') {
      void this.loadMe().catch(() => {})
    }
  }

  async deleteMessage(m: Message) {
    await this.api.deleteMessage(m.id)
    // an admin may delete in a channel they are not in, which sends them no event
    this.putMessage({ ...m, deleted: true, body: '', reactions: [], files: [], e2e: null })
  }

  // The event that follows updates the reactions.
  async toggleReaction(m: Message, emoji: string) {
    const me = this.s.me!.id
    const mine = m.reactions.some((r) => r.emoji === emoji && r.user_ids.includes(me))

    await (mine ? this.api.unreact(m.id, emoji) : this.api.react(m.id, emoji))
  }

  // --- files ---

  // upload sends a file right away; the message sends its id. In an encrypted dm the
  // server gets only an encrypted blob: its name, type and key go inside the message.
  // Throws what to show. Photos are made smaller by the app first (upload.image_max_px).
  async upload(
    channelId: string,
    file: UploadFile,
  ): Promise<{ file: FileInfo; sealed?: SealedFile }> {
    const limits = this.s.me!.limits
    const ch = this.s.channels[channelId]

    // gone from the list while the file got ready: whether it is encrypted is not known
    if (!ch) throw new Error('This conversation is not in your list any more.')

    // nothing goes up where nothing can be sent
    const why = this.e2e.blocked(ch)

    if (why) throw new Error(why)

    if (file.size > limits['upload.max_file_mb'] * 1024 * 1024) {
      throw new Error(`Larger than ${limits['upload.max_file_mb']} MB`)
    }

    if (this.e2e.encrypts(ch)) {
      const s = await this.e2e.sealFile(await file.bytes())
      const info = await this.api.uploadFile({
        name: 'encrypted',
        mime: 'application/octet-stream',
        data: s.data,
      })
      const sealed: SealedFile = {
        id: info.id,
        name: file.name,
        mime: file.mime || 'application/octet-stream',
        size: file.size,
        key: s.key,
        header: s.header,
      }

      return { file: info, sealed }
    }

    // encryption may have stopped in the meantime
    const stopped = this.e2e.blocked(this.s.channels[channelId])

    if (stopped) throw new Error(stopped)

    return { file: await this.api.uploadFile(file) }
  }

  // openSealedFile fetches a file of an encrypted message and decrypts it; null when it fails.
  async openSealedFile(f: SealedFile): Promise<Uint8Array | null> {
    const data = await this.api.fileBytes(f.id)

    return data && this.e2e.openFile(data, f)
  }

  // --- read cursors ---

  markRead(channelId: string) {
    const ch = this.s.channels[channelId]

    if (!ch || ch.last_read_seq >= ch.last_seq) return

    // every top level message is read now
    this.patchChannel(channelId, { last_read_seq: ch.last_seq, mention_count: 0 })
    this.api.readChannel(channelId, ch.last_seq).catch(() => {})
  }

  markThreadRead(rootId: string, lastId: string) {
    if (this.threadRead.get(rootId) === lastId) return

    this.threadRead.set(rootId, lastId)
    // a failed one goes again with the next change on screen
    this.api.readThread(rootId, lastId).catch(() => {
      if (this.threadRead.get(rootId) === lastId) this.threadRead.delete(rootId)
    })
  }

  // a read event from another device
  noteRead(channelId: string, lastReadSeq: number) {
    const ch = this.s.channels[channelId]

    if (ch) this.patchChannel(channelId, { last_read_seq: Math.max(ch.last_read_seq, lastReadSeq) })
  }

  // --- typing ---

  // startTyping shows "X is typing" for a few seconds; a new event keeps it on.
  startTyping(key: string, userId: string) {
    const list = this.s.typing[key] ?? []

    if (!list.includes(userId)) {
      this.store.set({ typing: { ...this.s.typing, [key]: [...list, userId] } })
    }

    const at = key + '/' + userId

    clearTimeout(this.typingTimers.get(at))
    this.typingTimers.set(
      at,
      setTimeout(() => this.stopTyping(key, userId), 5000),
    )
  }

  private stopTyping(key: string, userId: string) {
    const list = this.s.typing[key]

    if (list?.includes(userId)) {
      this.store.set({
        typing: { ...this.s.typing, [key]: list.filter((id) => id !== userId) },
      })
    }
  }

  // --- do not disturb ---

  private focusLicensed() {
    const l = this.s.me?.license

    return !!l?.on && l.features.includes('focus_mode')
  }

  // none: a server without the Pro module has no such choice. pro: it needs a license.
  focusChoice(): 'on' | 'pro' | 'none' {
    return this.focusLicensed() ? 'on' : this.s.me?.pro_build ? 'pro' : 'none'
  }

  dndOf(userId: string | undefined, now = Date.now()): DndNow | null {
    return dndNow(userId ? this.s.users[userId]?.dnd : null, this.focusLicensed(), now)
  }

  myDnd(now = Date.now()): DndNow | null {
    return dndNow(this.s.me?.dnd, this.focusLicensed(), now)
  }

  quietNow(userId: string, now = Date.now()): boolean {
    return !!this.dndOf(userId, now)?.quiet
  }

  private async patchDnd(dnd: Omit<DND, 'since'> | null) {
    try {
      this.setMe(await this.api.patchMe({ dnd }))
    } catch (e) {
      // the license ended and this client did not hear it: Focus shows as Pro again
      if (e instanceof ApiError && e.code === 'license_required')
        await this.loadMe().catch(() => {})

      throw e
    }
  }

  startDnd(until: Date | null, focus: boolean) {
    return this.patchDnd({ until: until?.toISOString() ?? null, mode: focus ? 'focus' : '' })
  }

  endDnd() {
    return this.patchDnd(null)
  }

  // how many notifications waited for this break; it goes when the break ends
  waited(now = Date.now()): number {
    const { count, until } = this.s.digest

    return until > now ? count : 0
  }

  noteDigest(count: number) {
    const d = this.myDnd()

    this.store.set({
      digest: { count, until: d?.focus && !d.quiet ? d.phaseEnd!.getTime() : 0 },
    })
  }

  // quietMembers: who in this dm has do not disturb on now; only they make notify anyway
  // mean anything.
  quietMembers(ch: Channel | undefined, now = Date.now()): string[] {
    if (ch?.kind !== 'dm') return []

    return (ch.member_ids ?? []).filter((id) => id !== this.s.me?.id && this.quietNow(id, now))
  }

  // --- what can be done to a message ---

  // a dm this device cannot write to takes no edits; nor does a message it cannot
  // read, or one that would now go to other people or keys (see E2e.editable).
  canEdit(m: Message): boolean {
    return (
      m.user_id === this.s.me?.id &&
      !m.call &&
      canWrite(this.s, this.s.channels[m.channel_id]) &&
      this.e2e.editable(m)
    )
  }

  // a row that did not open takes nothing: no reaction, no reply
  private opened(m: Message): boolean {
    return typeof this.e2e.plainOf(m) === 'object'
  }

  canReact(m: Message): boolean {
    return !m.call && canWrite(this.s, this.s.channels[m.channel_id]) && this.opened(m)
  }

  canReply(root: Message): boolean {
    const ch = this.s.channels[root.channel_id]

    return canWrite(this.s, ch) && !root.call && !root.deleted && this.opened(root)
  }

  // search covers only channels I am in and no dm: plain text the server gives
  // for one would show as someone's words.
  searchable(m: Message): boolean {
    const ch = this.s.channels[m.channel_id]

    return !!ch && !m.e2e && !this.e2e.isDm(ch.id, ch)
  }

  // --- drafts: they stay when you switch channels, and on this device ---

  loadDrafts(drafts: Record<string, string>) {
    this.drafts = { ...drafts, ...this.drafts }
  }

  draft(channelId: string, rootId?: string | null): string {
    return (
      this.drafts[viewKey(channelId, rootId)] ?? this.secretDrafts[viewKey(channelId, rootId)] ?? ''
    )
  }

  // The draft of an encrypted dm stays in memory: on disk it would be its plain text.
  setDraft(channelId: string, rootId: string | null | undefined, text: string) {
    const key = viewKey(channelId, rootId)
    const ch = this.s.channels[channelId]

    delete this.drafts[key]
    delete this.secretDrafts[key]

    if (text) {
      if (this.e2e.isDm(channelId, ch)) this.secretDrafts[key] = text
      else this.drafts[key] = text
    }

    clearTimeout(this.draftTimer)
    this.draftTimer = setTimeout(() => this.o.saveDrafts?.(this.drafts), 500)
  }

  clearDrafts() {
    clearTimeout(this.draftTimer)
    this.drafts = {}
    this.secretDrafts = {}
  }

  stop() {
    clearTimeout(this.refreshTimer)
    clearTimeout(this.draftTimer)

    for (const t of this.typingTimers.values()) clearTimeout(t)

    this.typingTimers.clear()
  }
}
