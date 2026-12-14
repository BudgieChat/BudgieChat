// Encrypted dms on this device. crypto.ts does the
// cryptography and trust.ts has the rules; this file keeps the device's lists
// and decides when to use them.
//
// Nothing the server says is trusted. The device keeps three lists of its own,
// my keys, a pin per person and a member set per dm, and checks everything the
// server shows against them. The lists never leave the device.
import type { Api } from './api'
import type { KeyValueStore, Sodium } from './adapters'
import { makeCrypto, type Crypto, type MyKey, type Recipient, type Where } from './crypto'
import { maxChars } from './selectors'
import type { Store } from './store'
import type { AppState } from './state'
import {
  approve,
  current,
  editAllowed,
  firstSight,
  gate,
  isVerified,
  loginKey,
  pickedMembers,
  seeKey,
  signer,
  verify,
  type Block,
  type Pin,
  type PubKey,
} from './trust'
import type { Channel, Envelope, Kdf, Message } from './types'

export type { Pin, PubKey }

// A decrypted message. files are the real ones; the server keeps them encrypted.
export interface Plain {
  body: string
  files?: SealedFile[]
}

// old: signed with a key of the sender that is not their current one
export type Opened = Plain & { old?: boolean }

// Why a message shows no text. pending: not known yet. nokey: no key on this
// device. http: dms need https. old_format: not a v6 envelope. unverified: signed
// with a key I do not trust for the sender. failed: no copy of mine opens.
// hidden: not shown at all. system: a reminder or call row, drawn from its fields.
export type Shut =
  'pending' | 'nokey' | 'http' | 'old_format' | 'unverified' | 'failed' | 'hidden' | 'system'

export interface SealedFile {
  id: string
  name: string
  mime: string
  size: number
  key: string
  header: string
}

// A key of mine, opened, with its public half to compare with the server's.
export type Held = MyKey & { pub: { box: string; sign: string } }

// What this device keeps of encrypted dms. It is never sent anywhere.
export interface Trust {
  pins: Record<string, Pin> // user id -> the keys I trust for them
  pending: Record<string, PubKey> // a new key of a verified person, until the user approves it
  dms: Record<string, string[] | null> // dm id -> its members; null: they come at first sight
  confirm: string[] // dms whose members the user confirms once before writing
  closed: string[] // dms nothing is written to
  changes: Record<string, number[]> // user id -> when their security code changed
  alarm: boolean // the login check of my key failed
  noRecovery: boolean // my key has no recovery code
  // the user id and workspace the server gave this account first. They stay with
  // the lists, also after a logout: other ids for the same login mean an alarm.
  ids?: { user: string; workspace: string }
}

export interface E2eState extends Trust {
  loaded: boolean // the lists are read from the device
  keyCount: number
  opened: number // grows when what plainOf gives may have changed
}

export const emptyTrust = (): Trust => ({
  pins: {},
  pending: {},
  dms: {},
  confirm: [],
  closed: [],
  changes: {},
  alarm: false,
  noRecovery: false,
})

export const emptyE2e = (): E2eState => ({ ...emptyTrust(), loaded: false, keyCount: 0, opened: 0 })

// storage names, by account: the server's address and the email the user typed,
// lower case. The server can rename neither, so it cannot hand me fresh lists.
// A logout drops only the private keys; pins and member sets stay.
const KEYS = 'budgie.keys.'
const TRUST = 'budgie.trust.'
const ACCOUNT = 'budgie.account.' // + server: the email typed there last
// what earlier versions kept by the server's user id, moved over once and removed
const OLD = { keys: 'budgie.e2e.keys.', trust: 'budgie.e2e.trust.' }
const V1 = { keys: 'budgie.xw.keys.', pins: 'budgie.xw.pins.', seen: 'budgie.xw.sealed.' }
const V1_ALSO = ['budgie.xw.lost.', 'budgie.xw.newest.', 'budgie.xw.confirmed.']
const LEGACY = [...Object.values(OLD), ...Object.values(V1), ...V1_ALSO]

type StoredKey = { kid: string; box: string; sign: string }

// fromV1 builds this device's lists from what v1 kept on it. A pin keeps only
// its current key; a verified one or one with two keys under a kid (split) is
// verified on that key. Member sets come only from v1's own record: dms of 3+
// people wait for the user to confirm them, a conflict never takes writes.
export function fromV1(
  c: Crypto,
  keys: StoredKey[],
  pins: Record<string, { box: string; sign: string; verified?: boolean; split?: string }>,
  seen: { members?: Record<string, string[]>; sealed?: string[]; conflict?: string[] } | string[],
): { keys: MyKey[]; trust: Trust } {
  const t = emptyTrust()
  const s = Array.isArray(seen) ? { sealed: seen } : seen

  for (const [id, p] of Object.entries(pins)) {
    const kid = c.keyId(p.box, p.sign)

    t.pins[id] = {
      keys: [{ kid, box: p.box, sign: p.sign }],
      verified_kid: p.verified || p.split ? kid : null,
    }
  }

  for (const id of s.sealed ?? []) t.dms[id] = null

  for (const [id, m] of Object.entries(s.members ?? {})) {
    if (!m.length && !s.conflict?.includes(id)) continue

    t.dms[id] = [...m]

    if (m.length >= 3) t.confirm.push(id)
  }

  for (const id of s.conflict ?? []) {
    t.dms[id] ??= []
    t.closed.push(id)
  }

  return { keys: keys.map((k) => c.opened(c.fromStored(k))), trust: t }
}

const TEXT: Record<Block | 'closed' | 'confirm' | 'loading', string> = {
  http: 'DMs are end-to-end encrypted and do not work over http.',
  no_key: 'Enter your password above to write encrypted messages on this device.',
  key_alarm:
    "The server shows a key for you that this device doesn't know. Encrypted messages are off.",
  members_changed:
    'The server changed who is in this conversation. Budgie never does this, so nothing is sent here.',
  no_key_yet: '%s has not set up encryption yet.',
  approve: "Approve %s's new security code above to write.",
  alone: 'Everyone else here is deactivated, so nobody would read a new message.',
  closed:
    'Your devices saw different people in this conversation, so nothing is sent here from this device.',
  confirm: 'Confirm who is in this conversation before you write from this device.',
  loading: 'Loading the people in this conversation…',
}
const ALARMS = [TEXT.key_alarm, TEXT.members_changed, TEXT.closed]

export const EDIT_CLOSED = "Can't edit: people or keys changed since you sent it."

// padded base64 with zero bits after the last byte only: libsodium opens a file with nothing else
const b64re =
  /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/][AQgw]==|[A-Za-z0-9+/]{2}[AEIMQUYcgkosw048]=)?$/
// how many bytes a base64 text holds, -1 when it is not padded base64
const b64bytes = (s: unknown) =>
  typeof s === 'string' && b64re.test(s) ? (s.length / 4) * 3 - (s.match(/=/g)?.length ?? 0) : -1

const samePub = (a: { box: string; sign: string } | null | undefined, b: typeof a) =>
  !!a && !!b && a.box === b.box && a.sign === b.sign

export interface E2eOptions {
  api: Api
  store: Store<AppState>
  sodium: () => Promise<Sodium>
  storage: (scope: string) => KeyValueStore
  secureStorage: (scope: string) => KeyValueStore
  secure: () => boolean // https: encrypted dms need it
}

export class E2e {
  private o: E2eOptions
  private plain: KeyValueStore
  private safe: KeyValueStore
  private old: KeyValueStore[] = [] // the workspace's stores, where older versions kept theirs
  private account = '' // server|email, see TRUST
  private mismatch = false // lists saved for other ids than /me gives now
  private typed = '' // the email the user typed here, lower case
  private keys: Held[] = [] // mine, oldest first; the last is current
  private c: Crypto | undefined
  private cryptoP: Promise<Crypto> | undefined
  private kids = new Map<string, string>() // box|sign -> kid
  private cache = new Map<string, Opened | Shut>()
  private gen = 0 // grows at each stop: a login that began before it keeps nothing

  constructor(o: E2eOptions) {
    this.o = o
    this.plain = o.storage('e2e')
    this.safe = o.secureStorage('e2e')
  }

  private get app() {
    return this.o.store.get()
  }
  private get state() {
    return this.o.store.get().e2e
  }
  private patch(p: Partial<E2eState>) {
    this.o.store.set({ e2e: { ...this.state, ...p } })
  }

  // setScope names the workspace's stores, where older versions kept their lists.
  setScope(scope: string) {
    this.old = [this.o.storage(scope), this.o.secureStorage(scope)]
  }

  // the web's server is the page's own origin
  private server() {
    return this.o.api.server || (globalThis as { location?: Location }).location?.origin || ''
  }

  // setAccount takes the email the user typed to log in, before the server says anything
  async setAccount(email: string) {
    const e = email.trim().toLowerCase()

    this.typed = e
    this.account = this.server() + '|' + e

    try {
      await this.plain.set(ACCOUNT + this.server(), JSON.stringify(e))
    } catch {
      // only this visit then
    }
  }

  // savedEmail is the email typed here last, for the login form
  async savedEmail(): Promise<string> {
    return this.read(this.plain, ACCOUNT + this.server(), '')
  }

  // email is the one the user typed: for asking the password again and for the
  // lists. /me's only when nothing was ever typed here.
  email(): string {
    return this.typed || this.app.me?.email || ''
  }

  crypto(): Promise<Crypto> {
    this.cryptoP ??= this.o
      .sodium()
      .then(makeCrypto)
      .then((c) => (this.c = c))

    return this.cryptoP
  }

  // --- storage: it may throw, and then only this visit knows ---

  private async read<T>(where: KeyValueStore | undefined, key: string, empty: T): Promise<T> {
    try {
      return JSON.parse((await where?.get(key)) ?? 'null') ?? empty
    } catch {
      return empty
    }
  }

  // setTrust changes the lists and keeps them. Every message is checked again.
  // ponytail: two tabs write over each other, the last one wins
  private setTrust(p: Partial<Trust>) {
    this.cache.clear()
    this.patch({ ...p, opened: this.state.opened + 1 })

    // not over lists an older version left under another id: they move only at a matching login
    if (!this.account || !this.state.loaded || this.mismatch) return

    const { loaded: _l, keyCount: _k, opened: _o, ...t } = this.state
    const at = TRUST + this.account

    void (async () => this.plain.set(at, JSON.stringify(t)))().catch(() => {})
  }

  private async saveKeys() {
    this.patch({ keyCount: this.keys.length })

    // over plain http any injected script could read them: memory only
    if (!this.account || !this.o.secure() || !this.c) return

    try {
      await this.safe.set(KEYS + this.account, JSON.stringify(this.keys.map(this.c.toStored)))
    } catch {
      // kept in memory only
    }
  }

  // stop drops the keys and what was read with them from memory
  stop() {
    this.gen++
    this.keys = []
    this.cache.clear()
    this.patch(emptyE2e())
  }

  // forget drops the private keys at logout, and what older versions kept. The
  // lists stay: the next login of this account checks against them again.
  async forget() {
    const me = this.app.me?.id ?? ''

    for (const where of new Set([this.plain, this.safe, ...this.old])) {
      try {
        if (where.keys) {
          for (const k of await where.keys())
            if ([KEYS, ...LEGACY].some((p) => k.startsWith(p))) await where.remove(k)
        } else {
          // it cannot list them, but a scoped store holds only this account
          await where.remove(KEYS + this.account)

          for (const p of LEGACY) await where.remove(p + me)
        }
      } catch {
        // no storage
      }
    }
  }

  // others drops the private keys of other accounts, left by a session that ended
  // without a logout, and what older versions kept for other users
  private async others(keep: string) {
    for (const where of new Set([this.plain, this.safe, ...this.old])) {
      try {
        for (const k of (await where.keys?.()) ?? []) {
          const key = k.startsWith(KEYS) && k !== KEYS + this.account
          const legacy = LEGACY.some((p) => k.startsWith(p) && k !== p + keep)

          if (key || legacy) await where.remove(k)
        }
      } catch {
        // no storage
      }
    }
  }

  // legacyOwner is the user id older versions saved their lists under here: mine
  // when any are mine, else the first one found. undefined when there are none.
  private async legacyOwner(userId: string): Promise<string | undefined> {
    const ids = new Set<string>()

    for (const where of this.old) {
      try {
        for (const k of (await where.keys?.()) ?? [])
          for (const p of LEGACY) if (k.startsWith(p)) ids.add(k.slice(p.length))
      } catch {
        // no storage
      }
    }

    return ids.has(userId) ? userId : ids.values().next().value
  }

  // --- my keys ---

  private held(c: Crypto, k: MyKey): Held {
    const { box, sign } = c.publicOf(k)

    return { ...k, pub: { box, sign } }
  }

  // loadKeys reads my keys and the lists from this device, before anything of the
  // server's is used, and drops anyone else's. v1's lists move over once.
  async loadKeys(userId: string) {
    const gen = this.gen

    // the email typed last here; a session from before any typing uses /me's
    this.typed = await this.savedEmail()
    this.account = this.server() + '|' + this.email().toLowerCase()
    let trust = await this.read<Trust | null>(this.plain, TRUST + this.account, null)
    let keys = await this.read<StoredKey[]>(this.safe, KEYS + this.account, [])
    const [oldPlain, oldSafe] = this.old
    const ids = { user: userId, workspace: this.app.me?.workspace?.uid ?? '' }
    // whose lists these are: the ids saved with them, or the names an older
    // version saved under; never only what /me says now
    const owner = trust ? userId : ((await this.legacyOwner(userId)) ?? userId)
    const saved = trust?.ids

    // other ids than the saved ones: nothing moves over or is written, and writing
    // stays closed until a login whose ids match
    this.mismatch =
      owner !== userId ||
      (!!saved && (saved.user !== ids.user || saved.workspace !== ids.workspace))
    await this.others(owner)

    if (!trust && !this.mismatch) {
      const before = {
        trust: await this.read<Trust | null>(oldPlain, OLD.trust + userId, null),
        keys: await this.read<StoredKey[]>(oldSafe, OLD.keys + userId, []),
      }
      const v1 = {
        keys: await this.read<StoredKey[]>(oldSafe, V1.keys + userId, []),
        // v1 itself read only its v3 pins
        pins: await this.read(oldPlain, V1.pins + userId, { v: 0, pins: {} }).then((p) =>
          p.v === 3 ? (p.pins ?? {}) : {},
        ),
        seen: await this.read(oldPlain, V1.seen + userId, {}),
      }

      trust = emptyTrust()

      if (before.trust || before.keys.length) {
        trust = before.trust ?? trust
        keys = before.keys
      } else if (v1.keys.length || Object.keys(v1.pins).length || Object.keys(v1.seen).length) {
        const got = fromV1(await this.crypto(), v1.keys, v1.pins, v1.seen)

        trust = got.trust
        keys = got.keys.map(this.c!.toStored)
      }
    }

    if (keys.length) await this.crypto()

    if (gen !== this.gen) return

    this.keys = keys.map((k) => this.held(this.c!, this.c!.fromStored(k)))
    this.patch({ ...emptyTrust(), ...trust, ...(!this.mismatch && { ids }), loaded: true })
    this.setTrust({})
    await this.saveKeys()

    // the old names go once the new ones are written; over http keys are not written
    for (const p of this.o.secure() ? LEGACY : []) {
      for (const where of this.old) {
        try {
          await where.remove(p + userId)
        } catch {
          // gone with the next logout
        }
      }
    }

    this.sync()
  }

  // rememberKeys checks my key right after a login or a new password. The
  // server's current key must open with dm_key to the public key /me shows;
  // loginKey says whether it is the one I have, a new one (a reset elsewhere)
  // or an alarm. It runs every login, also when the device has the key.
  async rememberKeys(userId: string, authKey: string, dmKey: Uint8Array) {
    const gen = this.gen
    const c = await this.crypto()

    await this.loadKeys(userId)
    const { key, has_recovery } = await this.o.api.myKeys(authKey)

    if (gen !== this.gen || !key) return

    const s = key.locked ? c.unlock(key.locked, dmKey) : null
    const k = s ? this.held(c, c.opened(s)) : undefined
    const opened = !!k && samePub(k.pub, key) && samePub(k.pub, this.app.me?.key)
    const kid = k?.kid ?? c.keyId(key.box, key.sign)
    const got = loginKey(
      this.keys.map((h) => h.kid),
      kid,
      opened,
    )

    if (got === 'add') {
      this.keys = [...this.keys, k!]
      await this.saveKeys()
    }

    this.setTrust({ alarm: got === 'alarm', noRecovery: !has_recovery })
    this.sync()
  }

  // unlock is for a device that has no key yet: the password opens it.
  async unlock(password: string) {
    const me = this.app.me!
    const c = await this.crypto()
    const pre = await this.o.api.prelogin(this.email())
    const { authKey, dmKey } = await c.derive(password, pre.salt, pre.kdf as Kdf)

    await this.rememberKeys(me.id, authKey, dmKey)
  }

  // myKey is my current key, when the server shows that one as mine.
  myKey(): Held | undefined {
    const k = this.keys.at(-1)

    return k && samePub(k.pub, this.app.me?.key) ? k : undefined
  }

  hasMyKey(): boolean {
    return !!this.myKey()
  }

  // keyAlarm: the login check failed, or the server shows an older key of mine
  keyAlarm(): boolean {
    const shown = this.app.me?.key

    return (
      this.mismatch || this.state.alarm || this.keys.slice(0, -1).some((k) => samePub(k.pub, shown))
    )
  }

  hadRecovery(): boolean {
    return !this.state.noRecovery
  }

  // newRecovery seals my current key with a new recovery code, for PUT /me/recovery
  async newRecovery() {
    const c = await this.crypto()
    const mine = this.myKey()

    if (!mine) throw new Error(TEXT.no_key)

    const raw = (await this.o.sodium()).randombytes_buf(16)
    const out = {
      kid: mine.kid,
      recovery_locked: c.lock(mine, c.recoveryKey(raw)),
      code: c.recoveryCode(raw),
    }

    raw.fill(0)

    return out
  }

  recoverySaved() {
    this.setTrust({ noRecovery: false })
  }

  // --- what is a dm ---

  active(): boolean {
    return this.o.secure()
  }

  known(id: string): boolean {
    return Object.hasOwn(this.state.dms, id)
  }

  // a user this device saw in a dm is a person, whatever the server says now
  private isBot(id: string): boolean {
    return !!this.app.users[id]?.bot && !Object.values(this.state.dms).some((m) => m?.includes(id))
  }

  private botDm(ch: Channel) {
    return ch.kind === 'dm' && !!ch.member_ids?.some((u) => this.isBot(u))
  }

  // isDm: messages here are encrypted. A dm this device keeps members for stays
  // one whatever the server shows; budgie's reminders dm is not one.
  isDm(id: string, ch: Channel | null | undefined = this.app.channels[id]): boolean {
    return this.known(id) || (ch?.id === id && ch.kind === 'dm' && !this.botDm(ch))
  }

  encrypts(ch: Channel | undefined): boolean {
    return !!ch && this.isDm(ch.id, ch)
  }

  // sync takes what the server shows now into the lists: the members of a dm
  // seen for the first time, and people's keys (first sight, or a changed code).
  // It writes state, so not while a screen draws.
  sync() {
    const t = this.state
    const { channels, users, me } = this.app

    if (!t.loaded || !me) return

    const dms = { ...t.dms }
    const pins = { ...t.pins }
    const pending = { ...t.pending }
    const changes = { ...t.changes }
    let confirm = t.confirm
    let dirty = false

    for (const ch of Object.values(channels)) {
      const ids = ch.member_ids ?? []
      // only once its people are known (one may be budgie), and each listed once
      const ok = ids.every((u) => users[u]) && new Set(ids).size === ids.length

      if (ch.kind !== 'dm' || dms[ch.id] || !ok || this.botDm(ch)) continue

      // a dm v1 knew without its members: the user confirms the list it gets now
      if (dms[ch.id] === null) confirm = [...confirm, ch.id]

      dms[ch.id] = [...ids]
      dirty = true
    }

    for (const u of this.c ? Object.values(users) : []) {
      if (!u.key || u.id === me.id) continue

      const shown = { kid: this.kidOf(u.key), box: u.key.box, sign: u.key.sign }
      const pin = pins[u.id]

      if (!pin) {
        pins[u.id] = firstSight(shown)
        dirty = true
        continue
      }

      if (shown.kid === current(pin).kid) {
        if (pending[u.id]) {
          delete pending[u.id]
          dirty = true
        }

        continue
      }

      if (pending[u.id]?.kid === shown.kid) continue

      const r = seeKey(pin, shown)

      // every change keeps its own line, per person
      changes[u.id] = [...(changes[u.id] ?? []), Date.now()]

      if (r.pending) pending[u.id] = shown
      else {
        pins[u.id] = r.pin
        delete pending[u.id]
      }

      dirty = true
    }

    if (dirty) this.setTrust({ dms, pins, pending, changes, confirm })
  }

  // the kid of a key the server shows, worked out here
  private kidOf(k: { box: string; sign: string }) {
    const at = k.box + '|' + k.sign
    let kid = this.kids.get(at)

    if (!kid) {
      kid = this.c!.keyId(k.box, k.sign)
      this.kids.set(at, kid)
    }

    return kid
  }

  // picked is a dm I started by picking people: its members are me and them,
  // and the server's channel and what this device keeps must agree.
  picked(ch: Channel, userIds: string[]) {
    const me = this.app.me!.id
    const stored = this.state.dms[ch.id] ?? null
    const server = ch.kind === 'dm' ? (ch.member_ids ?? []) : []
    const got = pickedMembers(me, userIds, server, stored)

    if (got) {
      if (!stored) this.setTrust({ dms: { ...this.state.dms, [ch.id]: got } })

      return
    }

    // the server, or what this device keeps, says other people: writing closes here
    this.setTrust({
      dms: { ...this.state.dms, [ch.id]: stored ?? [...new Set([me, ...userIds])] },
      closed: [...new Set([...this.state.closed, ch.id])],
    })
    throw new Error('The server opened a conversation with other people than you chose.')
  }

  // --- writing ---

  // blocked is why nothing can be written to this channel now, or ''.
  blocked(ch: Channel | undefined): string {
    if (!ch || !this.isDm(ch.id, ch)) return ''

    if (!this.o.secure()) return TEXT.http

    if (!this.state.loaded) return TEXT.loading

    const stored = this.state.dms[ch.id]

    if (!stored) return ch.kind === 'dm' ? TEXT.loading : TEXT.members_changed

    const { users, me } = this.app
    const { pins, pending } = this.state
    const members = stored.map((id) => ({
      id,
      deactivated: !!users[id]?.deactivated,
      pin: pins[id] ?? null,
      pending: !!pending[id],
    }))
    const b = gate({
      https: true,
      // an old key of mine shown says alarm, not "enter your password"
      haveKey: !!this.myKey() || this.keyAlarm(),
      keyAlarm: this.keyAlarm(),
      stored,
      server: ch.kind === 'dm' ? (ch.member_ids ?? []) : [],
      me: me!.id,
      members,
    })

    if (b) {
      const who = members.find(
        (m) => m.id !== me!.id && !m.deactivated && (b === 'approve' ? m.pending : !m.pin),
      )

      return TEXT[b].replace('%s', users[who?.id ?? '']?.display_name ?? 'A member')
    }

    if (this.state.closed.includes(ch.id)) return TEXT.closed

    return this.state.confirm.includes(ch.id) ? TEXT.confirm : ''
  }

  // the reasons that say someone may be in between, not a step to take
  alarming(why: string): boolean {
    return ALARMS.includes(why)
  }

  // the members a message goes to: me from my own key, the others from the pin
  private recipients(dmId: string): Recipient[] {
    const { users, me } = this.app
    const mine = this.myKey()!

    return (this.state.dms[dmId] ?? [])
      .filter((id) => !users[id]?.deactivated)
      .map((id) => {
        const k =
          id === me!.id ? { kid: mine.kid, box: mine.pub.box } : current(this.state.pins[id])

        return { user_id: id, kid: k.kid, box: k.box }
      })
  }

  // seal encrypts a message for a dm as it is now. The gate runs after the last
  // await, right before sealing. edit: the envelope of the message it changes.
  async seal(dmId: string, w: Where, plain: Plain, edit?: Envelope): Promise<Envelope> {
    const c = await this.crypto()

    this.sync()
    const ch = this.app.channels[dmId]
    const why = ch ? this.blocked(ch) : 'This conversation is not in your list any more.'

    if (why) throw new Error(why)

    if (!this.isDm(dmId, ch)) throw new Error('This conversation is not encrypted.')

    const to = this.recipients(dmId)

    if (edit && !editAllowed(edit.keys, to)) throw new Error(EDIT_CLOSED)

    return c.seal(plain, w, this.myKey()!, to)
  }

  // editable: my own message that opened, going to the same people under the same keys
  editable(m: Message): boolean {
    if (!this.isDm(m.channel_id)) return true

    const p = this.plainOf(m)

    return (
      typeof p === 'object' &&
      !!m.e2e &&
      !this.blocked(this.app.channels[m.channel_id]) &&
      editAllowed(m.e2e.keys, this.recipients(m.channel_id))
    )
  }

  async sealFile(data: Uint8Array) {
    return (await this.crypto()).sealFile(data)
  }

  async openFile(data: Uint8Array, f: SealedFile) {
    return (await this.crypto()).openFile(data, f.key, f.header)
  }

  // --- opening ---

  // plainOf is what a message shows: its text, or why there is none. In a dm it
  // goes through every step of "Açma", in order.
  // also: what a response says of the channel, like a reminder's; a dm by either is a dm.
  plainOf(m: Message, also?: Channel | null): Opened | Shut {
    const id = m.channel_id
    const ch = this.app.channels[id] ?? (also?.id === id ? also : undefined)

    // budgie's dm: only its own reminder rows, drawn from their fields
    if (!this.known(id) && ch && this.botDm(ch))
      return m.ref_id && !m.e2e && this.isBot(m.user_id) ? 'system' : 'hidden'

    if (!this.isDm(id, ch) && !this.isDm(id, also)) return m.e2e ? 'unverified' : { body: m.body }

    if (!this.o.secure()) return 'http'

    // members not known yet (a dm the server shows but this device has not taken
    // in, or one v1 knew without them): only step 1 can say anything
    const members = this.state.dms[id]

    if (!members) return m.e2e?.v === 6 ? 'pending' : 'old_format'

    if (!members.includes(m.user_id)) return 'hidden'

    if (m.call || m.ref_id) return 'system'

    if (m.deleted) return { body: '' }

    const e = m.e2e

    if (!e || e.v !== 6) return 'old_format'

    if (!this.keys.length || !this.c) return 'nokey'

    const w: Where = {
      channel_id: m.channel_id,
      parent_id: m.parent_id,
      parent_sender: m.parent_user_id,
      parent_client: m.parent_client_id,
      client_id: m.client_id,
      sender_id: m.user_id,
    }
    // all of it: another envelope under the same id is opened again
    const at = JSON.stringify([m.id, w, e])
    let got = this.cache.get(at)

    if (!got) {
      got = this.open(this.c, m, e, w)

      // ponytail: the last 2000 messages read; one scrolled back to opens again
      if (this.cache.size >= 2000) this.cache.delete(this.cache.keys().next().value!)

      this.cache.set(at, got)
    }

    return got
  }

  private open(c: Crypto, m: Message, e: Envelope, w: Where): Opened | Shut {
    const me = this.app.me!.id
    const s = signer(
      e.kid,
      m.user_id,
      me,
      this.keys.map((k) => ({ kid: k.kid, ...k.pub })),
      this.state.pins[m.user_id],
    )

    if (!s) return 'unverified'

    try {
      if (!c.verify(e, w, s.key.sign)) return 'hidden'

      const p = c.open(e, this.keys, me)

      if (!this.wellFormed(p)) return 'failed'

      return s.old ? { ...p, old: true } : p
    } catch {
      return 'failed'
    }
  }

  // wellFormed: only a plain text this app can draw. A member could seal
  // anything; one bad value must not break the conversation for everyone.
  private wellFormed(p: unknown): p is Plain {
    if (!p || typeof p !== 'object') return false

    const { body, files } = p as Plain

    // code points, as the composer counts them: the server cannot count inside it
    if (typeof body !== 'string' || [...body].length > maxChars(this.app)) return false

    if (files === undefined) return true

    if (!Array.isArray(files) || files.length > 10) return false

    const ids = new Set<string>()

    for (const f of files) {
      if (
        !f ||
        !/^[1-9]\d{0,18}$/.test(f.id) ||
        ids.has(f.id) ||
        typeof f.name !== 'string' ||
        typeof f.mime !== 'string' ||
        // the sender picks it: a negative or huge one breaks the size a card shows
        !(typeof f.size === 'number' && f.size >= 0 && f.size <= 1e12) ||
        b64bytes(f.key) !== 32 ||
        b64bytes(f.header) !== 24
      )
        return false

      ids.add(f.id)
    }

    return true
  }

  // --- people's keys ---

  // changes lists when the security code of someone in this dm changed, for its lines
  changesIn(dmId: string): { user_id: string; at: number }[] {
    const me = this.app.me?.id

    return (this.state.dms[dmId] ?? [])
      .filter((id) => id !== me)
      .flatMap((id) => (this.state.changes[id] ?? []).map((at) => ({ user_id: id, at })))
  }

  isVerified(userId: string): boolean {
    const p = this.state.pins[userId]

    return !!p && isVerified(p)
  }

  // securityCode is the code of my current key and the pin's: never a key the
  // server shows. mine and theirs are the kids it was made from, for verifyCode.
  async securityCode(
    userId: string,
  ): Promise<{ code: string[]; mine: string; theirs: string } | null> {
    const c = await this.crypto()

    this.sync()
    const mine = this.myKey()
    const pin = this.state.pins[userId]

    if (!mine || !pin) return null

    const theirs = current(pin)

    return { code: c.securityCode(mine.pub, theirs), mine: mine.kid, theirs: theirs.kid }
  }

  // verifyCode records a code the user compared, if both keys are still the ones it was made of
  verifyCode(userId: string, shown: { mine: string; theirs: string }) {
    const pin = this.state.pins[userId]
    const mine = this.myKey()
    const p = pin && mine && verify(pin, mine.kid, shown.mine, shown.theirs)

    if (!p) throw new Error('A key changed while you compared. Compare the new code.')

    this.setTrust({ pins: { ...this.state.pins, [userId]: p } })
  }

  // approveKey takes the new key of a verified person; they are not verified any more
  approveKey(userId: string) {
    const pin = this.state.pins[userId]
    const k = this.state.pending[userId]

    if (!pin || !k) return

    const { [userId]: _, ...pending } = this.state.pending

    this.setTrust({ pins: { ...this.state.pins, [userId]: approve(pin, k) }, pending })
  }

  // confirm: the user saw who is in a dm, once, before writing there
  // A set kept from before stays; an empty one takes the server's list.
  confirm(dmId: string) {
    const ch = this.app.channels[dmId]
    const kept = this.state.dms[dmId]
    const server = ch?.kind === 'dm' ? (ch.member_ids ?? []) : []

    this.setTrust({
      dms: kept?.length ? this.state.dms : { ...this.state.dms, [dmId]: [...server] },
      confirm: this.state.confirm.filter((id) => id !== dmId),
    })
  }
}
