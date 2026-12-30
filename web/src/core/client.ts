// One account on one server: createClient joins the parts and keeps them in step.
import { Api } from './api'
import type { Config } from './adapters'
import { Auth } from './auth'
import { Calls } from './calls'
import { E2e } from './e2e'
import { badgeCount, callerText, callKey, ringing, unread, watchIds } from './selectors'
import { Socket } from './socket'
import { emptyState, State, type AppState } from './state'
import { createStore, type Store } from './store'

const DRAFTS = 'budgie.drafts.'

export class Client {
  readonly api: Api
  readonly store: Store<AppState>
  readonly e2e: E2e
  readonly state: State
  readonly calls: Calls
  readonly socket: Socket
  readonly auth: Auth
  private config: Config
  private ended = false
  private deleting = false
  private missed?: 'unauthorized' | 'closed' | 'logout' // how the session ended meanwhile
  private stopEffects: (() => void) | undefined
  private watchExtra: string[] = []

  constructor(config: Config) {
    this.config = config
    const { platform, server } = config
    const store = createStore<AppState>(emptyState())

    this.store = store
    const onUnauthorized = () => this.sessionEnded('unauthorized')

    this.api = new Api({
      server,
      token: config.token,
      device: config.device,
      fetch: platform.fetch,
      form: (file) => platform.form(file),
      onUnauthorized,
    })
    const secure = config.secure ?? server.startsWith('https://')

    this.e2e = new E2e({
      api: this.api,
      store,
      sodium: platform.sodium,
      storage: (scope) => platform.storage(scope),
      secureStorage: (scope) => platform.secureStorage(scope),
      secure: () => secure,
    })
    this.state = new State({
      api: this.api,
      store,
      e2e: this.e2e,
      randomBytes: (n) => platform.randomBytes(n),
      onAccountMismatch: config.onAccountMismatch,
      saveDrafts: (drafts) => void this.saveDrafts(drafts),
    })
    this.calls = new Calls({
      api: this.api,
      store,
      platform: platform.call,
      send: (frame) => this.socket.send(frame),
    })
    this.socket = new Socket({
      server,
      api: this.api,
      store,
      state: this.state,
      e2e: this.e2e,
      calls: this.calls,
      open: platform.openSocket,
      lifecycle: platform.lifecycle,
      notify: platform.notify,
      onSessionEnded: (reason) => this.sessionEnded(reason),
      onAccountMismatch: config.onAccountMismatch,
    })
    this.auth = new Auth(this.api, this.e2e, () => this.state.loadMe())
  }

  get = () => this.store.get()
  subscribe = (f: (s: AppState) => void) => this.store.subscribe(f)

  // start needs a session. A 401 on GET /me comes out as an ApiError: logged out.
  async start() {
    this.ended = false
    await this.state.loadMe()
    const me = this.get().me!

    // the device's lists come before anything of the server's is used
    await this.e2e.loadKeys(me.id)
    await this.loadDrafts()
    this.stopEffects ??= this.effects()
    this.socket.start()
  }

  // stop ends this client; a logout wipes what the device keeps afterwards
  stop() {
    try {
      // leave the call while the socket is still open; leave also stops the mic and the pc
      if (this.calls.client.channel) this.calls.client.leave()

      // a dm call ringing here is not for the next account
      const notify = this.config.platform.notify

      // best effort, like leave: a broken notify must not stop the logout
      if (notify)
        for (const c of ringing(this.get()))
          try {
            notify.close(callKey(c.channel_id))
          } catch {}
    } finally {
      this.socket.stop()
      this.state.stop()
      this.e2e.stop()
      this.stopEffects?.()
      this.stopEffects = undefined
    }
  }

  // logout ends this session and wipes what this device keeps of it. A session that ends
  // any other way leaves the keys: they open again with the next login.
  async logout() {
    // the server closes the socket when the token goes: that is this logout, not another ending
    this.ended = true
    this.stop()
    await this.api.logout().catch(() => {})
    this.state.clearDrafts()
    await this.dropDrafts()
    await this.e2e.forget()
    this.api.token = null
    this.config.onSessionEnded?.('logout')
  }

  // deleteAccount deletes my account; auth_key proves the password. The server ends every
  // session while the answer is on its way: that is this deletion, not another ending.
  async deleteAccount(auth_key: string) {
    this.deleting = true

    try {
      await this.api.deleteMe(auth_key)
    } catch (e) {
      this.deleting = false

      if (this.missed) this.sessionEnded(this.missed)

      throw e
    }

    await this.logout()
  }

  private sessionEnded(reason: 'unauthorized' | 'closed' | 'logout') {
    if (this.ended) return

    if (this.deleting) {
      this.missed = reason

      return
    }

    this.ended = true
    this.stop()
    this.api.token = null
    this.config.onSessionEnded?.(reason)
  }

  // a phone sends its APNs or FCM token after login and whenever it changes
  setPushToken(token: string | null) {
    return this.api.putPushToken(token)
  }

  // people on a screen core does not know of, like a channel's settings
  watchAlso(ids: string[]) {
    this.watchExtra = ids
    this.socket.watch(watchIds(this.get(), ids))
  }

  badge() {
    return badgeCount(this.get())
  }

  // --- drafts on this device ---

  private draftStore() {
    const me = this.get().me

    return me
      ? { where: this.config.platform.storage(me.workspace.uid), key: DRAFTS + me.id }
      : null
  }

  private async loadDrafts() {
    const d = this.draftStore()

    if (!d) return

    try {
      this.state.loadDrafts(JSON.parse((await d.where.get(d.key)) ?? '{}'))
    } catch {
      // only this visit then
    }
  }

  private async saveDrafts(drafts: Record<string, string>) {
    const d = this.draftStore()

    try {
      await d?.where.set(d.key, JSON.stringify(drafts))
    } catch {
      // only this visit then
    }
  }

  private async dropDrafts() {
    const d = this.draftStore()

    try {
      await d?.where.remove(d.key)
    } catch {
      // nothing to do
    }
  }

  // What follows from the state by itself, on every client: the cursors of what is on
  // screen, whose presence to ask for, and the keys and dms the server shows.
  private effects() {
    let was: AppState | undefined
    let rung: string[] = []

    return this.store.subscribe((s) => {
      const before = was

      was = s

      if (!s.me) return

      const { channel_id, root_id } = s.view
      const ch = channel_id ? s.channels[channel_id] : undefined

      // dms and keys seen for the first time, and keys that changed
      if (
        s.users !== before?.users ||
        s.channels !== before?.channels ||
        s.e2e.keyCount !== before?.e2e.keyCount ||
        s.e2e.loaded !== before?.e2e.loaded
      ) {
        this.e2e.sync()
      }

      // read what is on screen; a thread view hides the channel
      if (s.focused && channel_id && ch) {
        if (!root_id && s.pages[channel_id] && unread(ch) > 0) this.state.markRead(channel_id)

        const last = root_id ? s.threads[root_id]?.replies.at(-1) : undefined

        if (root_id && last) this.state.markThreadRead(root_id, last.id)
      }

      if (s.channels !== before?.channels || s.view !== before?.view || s.pages !== before?.pages) {
        this.socket.watch(watchIds(s, this.watchExtra))
      }

      // a call that ended lets a phone in the background drop its socket
      if (s.call.channel !== before?.call.channel) this.socket.settleBackground()

      // a dm call rings on the device too, when the app is not in front. The sound is the app's.
      const rings = ringing(s)
      const notify = this.config.platform.notify

      if (notify) {
        const quiet = this.state.myDnd()?.quiet

        for (const c of rings) {
          if (!rung.includes(c.channel_id) && !quiet && !s.focused) {
            notify.show({
              key: callKey(c.channel_id),
              title: callerText(s, c),
              channelId: c.channel_id,
            })
          }
        }

        for (const id of rung) {
          if (!rings.some((c) => c.channel_id === id)) notify.close(callKey(id))
        }
      }

      rung = rings.map((c) => c.channel_id)
    })
  }
}

export function createClient(config: Config): Client {
  return new Client(config)
}
