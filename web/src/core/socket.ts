// The one websocket to the server: it brings events in and sends activity, view,
// presence_sub and typing out. After every (re)connect it syncs what it missed.
import { ApiError, type Api } from './api'
import type { Lifecycle, Notifier, OpenSocket, SocketLike } from './adapters'
import type { Calls } from './calls'
import type { E2e } from './e2e'
import { clock } from './format'
import { collapseKey, digestKey, digestTitle, notificationText } from './push'
import { nameOf } from './selectors'
import type { AppState, State } from './state'
import { viewKey } from './state'
import type { Store } from './store'
import type { Message, ServerEvent } from './types'

const OPEN = 1
// the server pings every 25 s, but a browser does not show pings: a socket quiet this long
// is asked for an answer, and one quiet for DEAD is gone (a half open TCP)
const QUIET = 25_000
const DEAD = 55_000

export interface SocketOptions {
  server: string
  api: Api
  store: Store<AppState>
  state: State
  e2e: E2e
  calls: Calls
  open: OpenSocket
  lifecycle?: Lifecycle
  notify?: Notifier
  onSessionEnded: (reason: 'unauthorized' | 'closed') => void
  onAccountMismatch?: () => void
}

export class Socket {
  private o: SocketOptions
  private ws: SocketLike | null = null
  private running = false
  private paused = false // in the background: a phone keeps no socket there
  private tries = 0 // failed connects in a row, for the backoff
  private rev = 0 // the biggest rev seen; sync starts from it
  private queue: ServerEvent[] | null = null // events that come while a sync runs
  private watched: string[] = []
  private typingSent = new Map<string, number>() // view key -> time
  private retryTimer: ReturnType<typeof setTimeout> | undefined
  private activityTimer: ReturnType<typeof setInterval> | undefined
  private unlisten: (() => void) | undefined
  private heard = 0 // when the socket last brought a frame

  constructor(o: SocketOptions) {
    this.o = o
  }

  private get s() {
    return this.o.store.get()
  }

  start() {
    if (this.running) return

    this.running = true
    const { lifecycle, store } = this.o

    if (lifecycle) {
      store.set({ focused: lifecycle.focused() })
      this.unlisten = lifecycle.onChange(() => this.onLifecycle())
    }

    this.activityTimer = setInterval(() => {
      this.checkAlive()
      this.sendActivity()
    }, 30_000)

    if (this.backgrounded()) this.paused = true
    else this.connect()
  }

  // stop closes everything; start begins again from the rev it had.
  stop() {
    this.running = false
    this.paused = false
    clearInterval(this.activityTimer)
    clearTimeout(this.retryTimer)
    this.unlisten?.()
    this.unlisten = undefined
    this.drop()
    this.o.store.set({ online: false, parked: false })
  }

  private drop() {
    const ws = this.ws

    this.ws = null
    this.queue = null

    if (ws) {
      ws.onmessage = null
      ws.onclose = null
      ws.close()
    }
  }

  private url(): string {
    return this.o.server.replace(/^http/, 'ws') + '/api/ws'
  }

  private connect() {
    clearTimeout(this.retryTimer)
    // one socket at a time: an old one left open takes a place of the session's 16
    this.drop()
    const sock = this.o.open(this.url(), this.o.api.token)

    this.ws = sock
    this.heard = Date.now()

    sock.onmessage = (msg) => {
      let e: ServerEvent

      if (this.ws === sock) this.heard = Date.now()

      try {
        e = JSON.parse(msg.data) as ServerEvent
      } catch {
        return
      }

      if (this.ws !== sock) return

      // a hello for someone else: another tab logged in with another account
      const me = this.s.me

      if (e.type === 'hello' && me && e.user_id !== me.id) {
        // its events are not mine
        this.drop()
        this.o.store.set({ online: false })
        this.o.onAccountMismatch?.()
      } else if (e.type === 'hello') void this.onHello(sock)
      else if (this.queue) this.queue.push(e)
      else this.apply(e)
    }

    sock.onclose = (e) => {
      if (this.ws !== sock) return

      this.ws = null
      this.queue = null
      this.o.store.set({ online: false })
      this.o.calls.socketLost()

      if (e.code === 4001) {
        // the session ended: a reconnect would only get a 401
        this.o.onSessionEnded('closed')

        return
      }

      if (e.code === 4002) {
        // too many sockets on one session: coming back at once would close another
        // one's, and so on. This one waits until it is used again.
        this.o.store.set({ parked: true })

        return
      }

      this.retryLater()
    }
  }

  // checkAlive asks a quiet socket for an answer (presence_sub gets a presence_list),
  // and drops one that stayed quiet, to connect again
  private checkAlive() {
    if (!this.ws) return

    const quiet = Date.now() - this.heard

    if (quiet < QUIET) return

    if (quiet < DEAD) {
      this.send({ type: 'presence_sub', user_ids: this.watched })

      return
    }

    this.drop()
    this.o.store.set({ online: false })
    this.o.calls.socketLost()
    this.retryLater()
  }

  private retryLater() {
    const delay = Math.min(30_000, 1000 * 2 ** this.tries++) * (0.5 + Math.random() / 2)

    this.retryTimer = setTimeout(() => void this.reconnect(), delay)
  }

  // A browser does not show why a websocket failed, so a 401 is found with GET /me.
  private async reconnect() {
    try {
      await this.o.state.loadMe()
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) {
        this.o.onSessionEnded('unauthorized')

        return
      }
    }

    if (this.running && !this.paused && !this.ws) this.connect()
  }

  // wake tries again now, instead of at the end of the backoff: the network came
  // back, or the device woke up.
  wake() {
    if (!this.running || this.paused || this.ws || this.s.parked) return

    clearTimeout(this.retryTimer)
    this.tries = 0
    void this.reconnect()
  }

  private async onHello(sock: SocketLike) {
    this.queue = []

    try {
      await this.resync(sock)
    } catch {
      if (this.ws === sock) sock.close() // and try again through reconnect, with backoff

      return
    }

    if (this.ws !== sock) return

    this.tries = 0
    const events = this.queue ?? []

    this.queue = null
    events.forEach((e) => this.apply(e))
    this.o.store.set({ ready: true, online: true })
    // the page on screen shows its own errors, like a channel that is gone
    this.o.state.reopen().catch(() => {})
    this.send({ type: 'view', ...this.s.view })
    this.send({ type: 'presence_sub', user_ids: this.watched })
    this.sendActivity()
    void this.o.calls.reconnected()

    // pins that failed to load keep encrypted dms shut: the network is back, so again
    const { e2e } = this.o

    if (this.s.e2e.pinsReady === 'failed' && e2e.hasMyKey()) {
      e2e.loadPins().then(
        () => e2e.retryFailed(),
        () => {},
      )
    }
  }

  private async resync(sock: SocketLike) {
    const { api, state } = this.o

    for (;;) {
      const page = await api.sync(this.rev)

      if (this.ws !== sock) return

      if ('reset' in page) {
        // the log cannot answer: start again from the server's state
        this.rev = page.rev
        state.clearMessages()
        break
      }

      for (const c of page.changes) {
        state.putMessage(c.message)
        this.rev = c.rev
      }

      if (!page.has_more) break
    }

    await Promise.all([state.loadChannels(), state.loadUsers()])
  }

  private apply(e: ServerEvent) {
    const { state, e2e, calls, notify } = this.o
    const uid = this.s.me?.workspace.uid ?? ''

    switch (e.type) {
      case 'message.new':
      case 'message.updated':
        // older than the sync page that was applied; one write can send two events
        // with the same rev (a reply and its root), so equal is not old
        if (e.rev < this.rev) return

        this.rev = e.rev
        state.putMessage(e.message)

        if (e.message.user_id !== this.s.me?.id) state.refreshChannels()

        if (e.notify) {
          // the first message of a new dm comes before the channel list knows the dm
          if (this.s.channels[e.message.channel_id]) this.showNotification(e.message)
          else
            state.loadChannels().then(
              () => this.showNotification(e.message),
              () => {},
            )
        }

        return
      case 'read':
        if ('root_id' in e) {
          notify?.close(collapseKey(uid, '', e.root_id))
        } else {
          state.noteRead(e.channel_id, e.last_read_seq)
          notify?.close(collapseKey(uid, e.channel_id))
        }

        state.refreshChannels() // for the mention count

        return
      case 'channel.updated':
        state.refreshChannels()

        return
      case 'member.joined':

      case 'member.left': {
        const list = this.s.members[e.channel_id]

        if (list) {
          const rest = list.filter((id) => id !== e.user_id)

          state.setMembers(e.channel_id, e.type === 'member.joined' ? [...rest, e.user_id] : rest)
        }

        if (e.user_id === this.s.me?.id) {
          if (e.type === 'member.left') state.leftChannel(e.channel_id)

          state.refreshChannels()
        }

        return
      }

      case 'user.updated':
        state.putUser(e.user)

        return

      case 'dnd.digest': {
        state.noteDigest(e.count)
        const d = state.myDnd()
        const back =
          d?.focus && !d.quiet
            ? `Focus break, back to quiet at ${clock(d.phaseEnd!.toISOString())}.`
            : ''

        if (e.notify && e.count && !this.s.focused) {
          notify?.show({ key: digestKey(uid), title: digestTitle(e.count), body: back })
        }

        return
      }

      case 'key_request':
        e2e.loadRequests().catch(() => {})

        return
      case 'key_request.given':
        // someone gave my old messages back; others may still give theirs
        e2e.retryFailed()
        state.clearMessages()
        state.reopen().catch(() => {})

        return
      case 'key_request.closed':
        // my old messages came back: load what is on screen again
        if (e2e.requestClosed(e.channel_id, e.user_id)) {
          state.clearMessages()
          state.reopen().catch(() => {})
        }

        return
      case 'license.updated':
        // encrypted messages lock or open with it: load what is on screen again
        state
          .loadMe()
          .then(() => {
            state.clearMessages()

            return state.reopen()
          })
          .catch(() => {})

        return
      case 'presence':
        this.o.store.set({ presence: { ...this.s.presence, [e.user_id]: e.status } })

        return
      case 'presence_list':
        this.o.store.set({ presence: e.statuses })

        return
      case 'typing':
        state.startTyping(viewKey(e.channel_id, e.root_id), e.user_id)

        return
      case 'call.updated':
      case 'call.offer':
      case 'call.speakers':
      case 'call.ended':
      case 'call.error':
        calls.event(e)

        return
    }
  }

  // The server sets notify on the one device that should show a message; this shows it
  // unless it is on screen. An encrypted message is not decrypted for a notification.
  private showNotification(m: Message) {
    const s = this.s
    const ch = s.channels[m.channel_id]
    const notify = this.o.notify

    if (!notify || !ch || !s.me) return

    const { channel_id, root_id } = s.view
    const onScreen =
      s.focused && channel_id === m.channel_id && (!m.parent_id || root_id === m.parent_id)

    if (onScreen) return

    const { title, body } = notificationText(m, ch, nameOf(s, m.user_id), (id) => nameOf(s, id))

    notify.show({
      key: collapseKey(s.me.workspace.uid, m.channel_id, m.parent_id),
      title,
      body,
      channelId: m.channel_id,
      rootId: m.parent_id ?? undefined,
    })
  }

  send(e: object) {
    if (this.ws?.readyState === OPEN && this.s.online) this.ws.send(JSON.stringify(e))
  }

  // --- what this client tells the server ---

  private sendActivity() {
    const a = this.o.lifecycle?.activity()

    if (a) this.send({ type: 'activity', ...a })
  }

  private backgrounded(): boolean {
    const a = this.o.lifecycle?.activity()

    return !!a && 'foreground' in a && !a.foreground
  }

  private onLifecycle() {
    const focused = this.o.lifecycle!.focused()

    if (focused !== this.s.focused) this.o.store.set({ focused })

    if (this.s.parked && focused) this.unpark()

    this.sendActivity()
    this.settleBackground()
  }

  // settleBackground: a phone in the background has no socket and polls nothing, pushes
  // tell it the rest. A running call keeps its socket, or it would end.
  settleBackground() {
    if (!this.running) return

    if (!this.backgrounded()) {
      if (this.paused) {
        this.paused = false
        this.connect()
      }

      return
    }

    if (this.paused || this.s.call.channel) return

    this.paused = true
    clearTimeout(this.retryTimer)
    this.drop()
    this.o.store.set({ online: false })
  }

  // unpark connects a socket the server closed for a newer one; this one is in use now.
  unpark() {
    this.o.store.set({ parked: false })
    this.connect()
  }

  // setView says which channel or thread is on screen: the server needs it for typing
  // events, and the state to know what to load again and to read.
  setView(channelId?: string, rootId?: string) {
    const view = channelId ? { channel_id: channelId, root_id: rootId } : {}

    this.o.store.set({ view })
    this.send({ type: 'view', ...view })
  }

  // watch asks for the presence of these people; each call replaces the last one.
  watch(ids: string[]) {
    const next = [...new Set(ids)].sort().slice(0, 1000)

    if (next.join() === this.watched.join()) return

    this.watched = next
    this.send({ type: 'presence_sub', user_ids: next })
  }

  sendTyping(channelId: string, rootId?: string) {
    const key = viewKey(channelId, rootId)

    if (Date.now() - (this.typingSent.get(key) ?? 0) < 3000) return

    this.typingSent.set(key, Date.now())
    this.send({ type: 'typing', channel_id: channelId, root_id: rootId })
  }
}
