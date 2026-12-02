// Encrypted direct messages on this device: my keys, the keys I pinned for
// other people, and the text of messages once decrypted. crypto.ts does the
// cryptography and loads lazily; this file only decides when.
//
// Keys the server lists are checked against what this device knows: mine
// against my secret keys, other people's against my pins. The server can hold
// messages back; swapping a key in shows as a changed code, or fails.
import { ApiError, type Api } from './api'
import type { KeyValueStore, Sodium } from './adapters'
import { cmpId } from './list'
import { makeCrypto, type Crypto, type MyKey, type Recipient, type Where } from './crypto'
import type { Store } from './store'
import type { AppState } from './state'
import type { Channel, Envelope, Kdf, Message, PublicKey } from './types'

// A decrypted message. files are the real ones; the server keeps them encrypted.
// at is when the sender sealed it, by their clock.
export interface Plain {
  body: string
  files?: SealedFile[]
  at?: number
}

// A message as read: late when it was sealed long before or after the time the
// server shows, like an old message the server shows again.
// unchecked when signed with a key of theirs newer than the one whose code I checked, or
// with a key of mine this device does not hold.
export type Opened = Plain & { late?: boolean; unchecked?: boolean }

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

// A key I trust for someone: the first one I saw, or one I checked by its code.
// signs has the sign key of every key of theirs I took, for their old messages.
// fresh when taken on a device that had no pins: see loadPins.
export interface Pin extends PublicKey {
  verified: boolean
  signs?: Record<string, string>
  fresh?: boolean
}

// A request of someone who lost their keys, in one of my dms.
export interface KeyRequest {
  channel_id: string
  user_id: string
  kid: string
}

// What screens read. My secret keys are not in it, so they stay out of app logs.
export interface E2eState {
  keyCount: number
  forged: boolean // the server listed a key as mine that my password did not seal
  pins: Record<string, Pin> // user id -> pin
  pinsReady: 'no' | 'yes' | 'failed' // the server's pins joined with this device's
  pinsFresh: boolean // no pins came, from the server or this device
  requests: KeyRequest[] // others asking me for their old keys
  asked: string[] // dms where my own request is open
  missing: string[] // dms with messages sealed to none of my keys
  opened: number // grows when a message finishes decrypting, so screens read plainOf again
}

export const emptyE2e = (): E2eState => ({
  keyCount: 0,
  forged: false,
  pins: {},
  pinsReady: 'no',
  pinsFresh: false,
  requests: [],
  asked: [],
  missing: [],
  opened: 0,
})

// storage names, each by user id; the web has kept keys under these
const STORE = 'budgie.keys.'
const PINS = 'budgie.pins.' // this device's copy: the server could drop or roll back its own
const LOST = 'budgie.lost.'
const SEALED = 'budgie.sealed.' // dms seen, see Seen
const NEWEST = 'budgie.newest.' // see newest
const PREFIXES = [STORE, PINS, LOST, SEALED, NEWEST]

// isKid: a positive decimal string of at most 19 digits, no leading zero.
const isKid = (k: unknown): k is string => typeof k === 'string' && /^[1-9]\d{0,18}$/.test(k)

// kidCmp orders two kids, NaN when either is not a kid. Every comparison with
// NaN is false, so write checks as "kidCmp(x, y) > 0" holds.
const kidCmp = (a: unknown, b: unknown) => (isKid(a) && isKid(b) ? cmpId(a, b) : NaN)

// Seen is what my devices saw of dms: their members as first seen, which never
// change on the server, and the ones seen encrypted. It goes with the pins, so
// a new device knows it too. conflict
// has the dms two of my devices first saw with other members: one of them was
// shown a list the server made, so nothing is written there again.
interface Seen {
  members: Record<string, string[]>
  sealed: string[]
  conflict?: string[]
}

// what the server keeps for me, sealed: my pins and the dms I saw
interface Synced {
  v: 2
  pins: Record<string, Pin>
  seen: Seen
  fresh?: true // saved before anyone was pinned, on a device that had no pins
}

const sameSet = (a: string[], b: string[]) =>
  a.length === b.length && a.every((id) => b.includes(id))

const same = (h: Held, k: { box: string; sign: string }) =>
  h.pub.box === k.box && h.pub.sign === k.sign

// mergePins keeps, for each person, the pin of the newer key; for the same key
// what both sides know. Two keys under one kid mean one copy was given a forged
// key: the checked one wins, and with none checked neither counts as checked.
// A kid with two sign keys is dropped.
export function mergePins(a: Record<string, Pin>, b: Record<string, Pin>): Record<string, Pin> {
  const out = { ...a }

  for (const [id, p] of Object.entries(b)) {
    const q = out[id]

    if (!q || kidCmp(p.kid, q.kid) > 0) out[id] = p
    else if (p.kid !== q.kid) continue
    else if (p.box !== q.box || p.sign !== q.sign)
      out[id] = p.verified === q.verified ? { ...q, verified: false } : p.verified ? p : q
    else {
      const signs = { ...q.signs, ...p.signs }

      for (const kid in signs) if (q.signs?.[kid] && q.signs[kid] !== signs[kid]) delete signs[kid]

      const fresh = (p.fresh && q.fresh) || undefined

      out[id] = { ...p, verified: p.verified || q.verified, signs, fresh }
    }
  }

  return out
}

// mergeSeen joins what two sides saw of dms. Two first sights with other
// members are a conflict for good, and only who is in both counts as a member.
function mergeSeen(a: Seen, b: Seen): Seen {
  const members = { ...a.members }
  const conflict = new Set([...(a.conflict ?? []), ...(b.conflict ?? [])])

  for (const [id, m] of Object.entries(b.members)) {
    const was = members[id]

    if (!m.length) continue

    if (was?.length && !sameSet(was, m)) {
      conflict.add(id)
      members[id] = was.filter((u) => m.includes(u))
    } else members[id] = m
  }

  return { members, sealed: [...new Set([...a.sealed, ...b.sealed])], conflict: [...conflict] }
}

const b64re = /^[A-Za-z0-9+/]+={0,2}$/

// SKEW is how far a sender's clock may be from the server's
const SKEW = 60 * 60 * 1000

export interface E2eOptions {
  api: Api
  store: Store<AppState>
  sodium: () => Promise<Sodium>
  storage: (scope: string) => KeyValueStore
  secureStorage: (scope: string) => KeyValueStore
  secure: () => boolean // https: encrypted messages need it
}

export class E2e {
  private api: Api
  private appStore: Store<AppState>
  private o: E2eOptions

  private plain: KeyValueStore | undefined
  private safe: KeyValueStore | undefined
  private keys: Held[] = [] // mine, opened; storage keeps them between visits
  private seen: Seen = { members: {}, sealed: [] }
  private cryptoP: Promise<Crypto> | undefined
  private alarms = new Set<string>()

  private history = new Map<string, Promise<PublicKey[]>>() // someone's keys, per newest kid
  private openedMap = new Map<string, Opened | 'failed'>() // decrypted once, by all shown with it
  private opening = new Set<string>()
  private newest = new Map<string, number>() // see versionOf
  private saving: ReturnType<typeof setTimeout> | undefined
  private firstOf = new Map<string, { id: string; key: string }>()
  private twice = new Set<string>()

  private pinsLoaded: Promise<void> | undefined
  private pinsSynced = false // the server's pins are in: a save cannot drop them
  private pinning = new Map<string, Promise<Pin | undefined>>()

  constructor(o: E2eOptions) {
    this.o = o
    this.api = o.api
    this.appStore = o.store
  }

  private get app() {
    return this.appStore.get()
  }
  private get state() {
    return this.appStore.get().e2e
  }
  private patch(p: Partial<E2eState>) {
    this.appStore.set({ e2e: { ...this.state, ...p } })
  }

  // setScope says whose storage this is, once the workspace is known.
  setScope(scope: string) {
    this.plain = this.o.storage(scope)
    this.safe = this.o.secureStorage(scope)
  }

  crypto(): Promise<Crypto> {
    this.cryptoP ??= this.o.sodium().then(makeCrypto)

    return this.cryptoP
  }

  // --- storage: it may throw, and then only this visit knows ---

  private async write(key: string, value: unknown) {
    try {
      if (value) await this.plain?.set(key, JSON.stringify(value))
      else await this.plain?.remove(key)
    } catch {
      // only this visit then
    }
  }

  private async read<T>(key: string, empty: T): Promise<T> {
    try {
      return JSON.parse((await this.plain?.get(key)) ?? 'null') ?? empty
    } catch {
      return empty
    }
  }

  // stop drops the keys and what was read with them from memory. The save that waits goes
  // now, or rollback checks forget the newest texts; a logout drops it (keep false), else it
  // would write back what forget removes.
  stop(keep = true) {
    const me = this.app.me

    if (keep && this.saving && me) void this.write(NEWEST + me.id, [...this.newest])

    clearTimeout(this.saving)
    this.saving = undefined
    this.keys = []
    this.seen = { members: {}, sealed: [] }
    this.history.clear()
    this.openedMap.clear()
    this.opening.clear()
    this.newest.clear()
    this.firstOf.clear()
    this.twice.clear()
    this.pinning.clear()
    this.pinsLoaded = undefined
    this.pinsSynced = false
  }

  // forget drops what this device keeps of encrypted messages: at logout, and
  // for another user who logged in here before.
  async forget(keep = '') {
    const me = this.app.me?.id

    for (const where of [this.plain, this.safe]) {
      if (!where) continue

      try {
        if (where.keys) {
          for (const k of await where.keys()) {
            if (PREFIXES.some((p) => k.startsWith(p) && k !== p + keep)) await where.remove(k)
          }
        } else if (!keep && me) {
          // it cannot list them, but a scoped store holds only this workspace
          for (const p of PREFIXES) await where.remove(p + me)
        }
      } catch {
        // no storage
      }
    }
  }

  // --- dms seen ---

  // see notes a dm, and that it is encrypted when sealed
  private see(channelId: string, sealed = false) {
    const { me, channels } = this.app

    if (!me) return

    const ch = channels[channelId]
    const seen = this.seen
    // a dm in conflict keeps what is left of its members, even nobody
    const members =
      ch?.kind === 'dm' && !seen.conflict?.includes(channelId) ? (ch.member_ids ?? []) : []
    // only after my other devices' list is in: a first sight before it could
    // take the place of theirs
    const add = this.state.pinsReady === 'yes' && !seen.members[channelId]?.length && members.length

    if (!add && (!sealed || seen.sealed.includes(channelId))) return

    if (add) seen.members[channelId] = [...members]

    if (sealed && !seen.sealed.includes(channelId)) seen.sealed.push(channelId)

    // not while a screen is reading this
    queueMicrotask(() => {
      void this.write(SEALED + me.id, seen)
      void this.savePins().catch(() => {})
    })
  }

  // wasEncrypted: this dm was encrypted, by the server's word or by what my
  // devices saw before, whatever kind the server calls the channel now.
  wasEncrypted(ch: Channel | undefined): boolean {
    if (!ch) return false

    if (ch.kind === 'dm' && ch.encrypted) this.see(ch.id, true)

    return this.seen.sealed.includes(ch.id)
  }

  // othersListed: the server lists other members for a dm than my devices saw
  private othersListed(ch: Channel): boolean {
    const was = this.seen.members[ch.id]

    if (this.seen.conflict?.includes(ch.id)) return true

    return !!was?.length && (ch.kind !== 'dm' || !sameSet(was, ch.member_ids ?? []))
  }

  // --- my keys ---

  private held(c: Crypto, k: MyKey): Held {
    const { box, sign } = c.publicOf(k)

    return { ...k, pub: { box, sign } }
  }

  // loadKeys reads my keys from this device, and drops anyone else's: whoever
  // used this browser before me logged out, or was logged out.
  async loadKeys(userId: string) {
    await this.forget(userId)
    const s = await this.read<Seen | string[]>(SEALED + userId, { members: {}, sealed: [] })

    this.seen = Array.isArray(s) ? { members: {}, sealed: s } : s
    this.newest = new Map(await this.read<[string, number][]>(NEWEST + userId, []))

    try {
      const list = JSON.parse((await this.safe?.get(STORE + userId)) ?? '[]')

      if (list.length) {
        const c = await this.crypto()

        this.keys = list.map((k: Parameters<Crypto['fromStored']>[0]) =>
          this.held(c, c.fromStored(k)),
        )
        this.patch({ keyCount: this.keys.length })
      }
    } catch {
      // no storage (private window): the password opens the keys each visit
    }
  }

  private async saveKeys(userId: string, keys: Held[], c: Crypto) {
    const byKid = new Map(this.keys.map((k) => [k.kid, k]))

    for (const k of keys) byKid.set(k.kid, k)

    this.keys = [...byKid.values()].sort((a, b) => cmpId(a.kid, b.kid))
    this.patch({ keyCount: this.keys.length })

    // over plain http any injected script could read them: memory only
    if (!this.o.secure()) return

    try {
      await this.safe?.set(STORE + userId, JSON.stringify(this.keys.map(c.toStored)))
    } catch {
      // kept in memory only
    }
  }

  // rememberKeys opens my keys with the keys a password gave, right after a login
  // or a new password, and keeps them on this device. A key is taken only when it
  // opens to the public keys the server lists with it: a row the server made
  // from a copy of my sealed keys would put its own public key in my name.
  //
  // After a reset the old keys open with no password. A key this device still
  // holds is sealed again with the new one, for every device; one nobody holds
  // is lost, and the other members of each encrypted dm are asked to give its
  // messages back (see requestLost).
  async rememberKeys(userId: string, authKey: string, dmKey: Uint8Array) {
    const c = await this.crypto()

    await this.loadKeys(userId)
    const { keys } = await this.api.myKeys(authKey)
    const opened: Held[] = []
    let lost = false
    let forged = false

    for (const k of keys) {
      const mine = this.keys.find((h) => h.kid === k.kid)

      if (k.locked) {
        const s = c.unlock(k.locked, dmKey)
        const h = s && this.held(c, { kid: k.kid, ...s })

        if (h && same(h, k)) opened.push(h)
        else forged = true
      } else if (mine && same(mine, k)) {
        // another device may have sealed it first
        await this.api.lockKey(k.kid, authKey, c.lock(mine, dmKey)).catch(() => {})
      } else if (mine) {
        forged = true
      } else {
        lost = true
      }
    }

    // the newest key always has the password on it
    if (keys.length && !keys.at(-1)!.locked) forged = true

    this.patch({ forged })
    await this.saveKeys(userId, opened, c)

    if (lost) await this.write(LOST + userId, true)
  }

  // unlock is for a device that has no keys yet: the password opens them.
  async unlock(password: string) {
    const me = this.app.me!
    const c = await this.crypto()
    const pre = await this.api.prelogin(me.email)
    const { authKey, dmKey } = await c.derive(password, pre.salt, pre.kdf as Kdf)

    await this.rememberKeys(me.id, authKey, dmKey)
    await this.loadPins()
    this.retryFailed()
  }

  // myKey is my newest key: the one the server shows, if this device holds it
  // with the same public keys.
  myKey(): Held | undefined {
    const k = this.app.me?.key
    const h = k && this.keys.find((h) => h.kid === k.kid)

    return h && same(h, k) ? h : undefined
  }

  // hasMyKey is myKey for screens, without handing out the secret key.
  hasMyKey(): boolean {
    return !!this.myKey()
  }

  // tampered: the server shows a key as mine that is not the one I hold.
  tampered(): boolean {
    const k = this.app.me?.key

    return this.state.forged || (!!k && this.keys.some((h) => h.kid === k.kid) && !this.myKey())
  }

  // --- when to encrypt ---

  // active: this connection is https (WebCrypto and the whole point need it; a
  // LAN address over http is not).
  active(): boolean {
    return this.o.secure()
  }

  // encrypts says a message to this channel goes encrypted.
  encrypts(ch: Channel | undefined): boolean {
    return !!ch && ch.kind === 'dm' && this.active() && !!this.myKey()
  }

  // the reasons that say someone may be in between, not a step to take
  private alarm(why: string): string {
    this.alarms.add(why)

    return why
  }
  alarming(why: string): boolean {
    return this.alarms.has(why)
  }

  // blocked is why nothing can be sent to this channel now, or ''.
  blocked(ch: Channel | undefined): string {
    const { me, users } = this.app
    const seen = this.seen

    if (ch && this.othersListed(ch)) {
      return this.alarm(
        seen.conflict?.includes(ch.id)
          ? 'Your devices first saw different people in this conversation, which Budgie never does. Someone may have changed the server, so nothing is sent here.'
          : 'The server now lists other people in this conversation than before, which Budgie never does. Someone may have changed the server, so nothing is sent here.',
      )
    }

    // a dm with nobody active left: a new message would reach no one
    const rest = (ch?.member_ids ?? []).filter((id) => id !== me?.id)

    if (ch?.kind === 'dm' && rest.length && rest.every((id) => users[id]?.deactivated)) {
      return 'Everyone else here is deactivated, so nobody would read a new message.'
    }

    if ((ch?.kind === 'dm' || ch?.encrypted) && this.active() && this.tampered()) {
      return this.alarm(
        'The server lists a key as yours that this device did not make, so encrypted messages are off. Someone may have changed the server.',
      )
    }

    // over https a dm is never written in plain text: not even its first message
    if (ch?.kind === 'dm' && this.active() && !this.myKey()) {
      return 'Enter your password above to write encrypted messages on this device.'
    }

    if (this.wasEncrypted(ch) && ch?.kind !== 'dm') {
      return this.alarm(
        'The server now shows an encrypted conversation as a channel, which Budgie never does. Someone may have changed the server, so nothing is sent here.',
      )
    }

    // the server takes no plain text here
    if (this.wasEncrypted(ch) && !this.o.secure()) {
      return 'This conversation is encrypted. It opens only over https.'
    }

    if (!this.encrypts(ch)) return ''

    // what my devices know of this dm and its people comes with the pins: before
    // them a swapped key looks new
    if (this.state.pinsReady !== 'yes') {
      return this.state.pinsReady === 'failed'
        ? 'The keys you checked before did not load. Reload the page to write here.'
        : 'Loading the keys you checked…'
    }

    return this.keyProblem(ch!)
  }

  // --- sealing and opening ---

  private recipients(ch: Channel): Recipient[] {
    const me = this.myKey()!
    const { me: user, users } = this.app

    return (ch.member_ids ?? []).flatMap((id) => {
      // my own key from this device, not from the server
      if (id === user?.id) return [{ user_id: id, kid: me.kid, box: me.pub.box }]

      // nor to a deactivated account, which could read it once back
      const u = users[id]

      return u?.key && !u.deactivated ? [{ user_id: id, kid: u.key.kid, box: u.key.box }] : []
    })
  }

  async seal(ch: Channel, w: Where, plain: Plain): Promise<Envelope> {
    const c = await this.crypto()

    this.see(ch.id, true)

    // an edit is sealed after the text it replaces, even from a device whose clock is behind
    const at = Math.max(Date.now(), (this.newest.get(w.sender_id + ':' + w.client_id) ?? 0) + 1)

    return c.seal({ ...plain, at }, w, this.myKey()!, this.recipients(ch))
  }

  async sealFile(data: Uint8Array) {
    return (await this.crypto()).sealFile(data)
  }

  async openFile(data: Uint8Array, f: SealedFile) {
    return (await this.crypto()).openFile(data, f.key, f.header)
  }

  private historyOf(userId: string): Promise<PublicKey[]> {
    const at = userId + ':' + (this.app.users[userId]?.key?.kid ?? '')

    if (!this.history.has(at)) {
      const got = this.api.userKeys(userId).then((r) => r.keys)

      this.history.set(at, got)
      got.catch(() => this.history.delete(at))
    }

    return this.history.get(at)!
  }

  // signKey is the key that checks someone's messages of a kid. Mine are on this
  // device; others' are in my pin. A kid between my pin and the key the server
  // shows now comes from the server, as the "code changed" banner shows; an
  // older kid the pin does not have is one the server made up.
  private async signKey(userId: string, kid: string): Promise<string | undefined> {
    if (!isKid(kid)) return undefined

    if (userId === this.app.me?.id) {
      const h = this.keys.find((k) => k.kid === kid)

      if (h) return h.pub.sign

      // a key of mine this device does not hold, lost with a reset. Only the server vouches
      // for it, so it never becomes a pin and openMessage marks the message unchecked.
      // A reset makes a newer key, which a login opens: a lost one is older than what I hold.
      if (!(this.keys.every((k) => isKid(k.kid)) && this.keys.some((k) => kidCmp(kid, k.kid) < 0)))
        return undefined

      return (await this.historyOf(userId)).find((k) => k.kid === kid)?.sign
    }

    const pin = await this.pinOf(userId)

    if (!pin) return undefined

    const known = pin.signs?.[kid] ?? (pin.kid === kid ? pin.sign : undefined)

    if (known) return known

    const now = this.app.users[userId]?.key

    if (!(kidCmp(kid, pin.kid) > 0 && kidCmp(kid, now?.kid) <= 0)) return undefined

    if (now!.kid === kid) return now!.sign

    return (await this.historyOf(userId)).find((k) => k.kid === kid)?.sign
  }

  // plainOf is a message's text: an Opened, 'pending' while it decrypts, 'failed'
  // when it does not open (a bad signature, or sealed to no key of mine),
  // or 'nokey' while this device has no keys.
  // A result that comes later grows e2e.opened in the store.
  plainOf(m: Message): Opened | 'pending' | 'failed' | 'nokey' {
    if (!m.e2e) return { body: m.body }

    this.see(m.channel_id, true)

    if (!this.keys.length) return 'nokey'

    // all the message says: the same id with another sender or place is opened again
    const id = JSON.stringify([
      m.id,
      m.edited_at,
      m.channel_id,
      m.parent_id,
      m.client_id,
      m.user_id,
      m.e2e.sig,
    ])
    const got = this.openedMap.get(id)

    // an older text than one seen since, opened before
    if (typeof got === 'object' && got.at && got.at < (this.newest.get(this.versionOf(m)) ?? 0))
      return { ...got, late: true }

    if (got) {
      this.remember(id, got)

      return got
    }

    if (!this.opening.has(id)) {
      this.opening.add(id)
      // later: this runs while a screen is reading, and opening writes state
      queueMicrotask(() => {
        void this.openMessage(m, id).then((p) => {
          this.opening.delete(id)
          this.remember(id, p)
          this.patch({ opened: this.state.opened + 1 })
        })
      })
    }

    return 'pending'
  }

  // ponytail: the last 2000 texts read; one scrolled back to opens again
  private remember(id: string, p: Opened | 'failed') {
    this.openedMap.delete(id)
    this.openedMap.set(id, p)

    if (this.openedMap.size > 2000) this.openedMap.delete(this.openedMap.keys().next().value!)
  }

  private async openMessage(m: Message, id: string): Promise<Opened | 'failed'> {
    try {
      const e = m.e2e as Envelope
      const me = this.app.me!.id

      if (!e.keys.some((k) => k.user_id === me && this.keys.some((h) => h.kid === k.kid))) {
        // sealed to a key a reset lost: someone in the dm can give it back
        if (!this.state.missing.includes(m.channel_id))
          this.patch({ missing: [...this.state.missing, m.channel_id] })

        return 'failed'
      }

      // only from someone my devices saw in this dm
      const members = this.seen.members[m.channel_id]
      const conflict = this.seen.conflict?.includes(m.channel_id)

      if ((members?.length || conflict) && !members?.includes(m.user_id)) return 'failed'

      const c = await this.crypto()
      const sign = await this.signKey(m.user_id, e.kid)

      if (!sign) return 'failed'

      const w = {
        channel_id: m.channel_id,
        parent_id: m.parent_id,
        client_id: m.client_id,
        sender_id: m.user_id,
      }
      const p = c.open(e, w, sign, this.keys, me)

      if (!this.wellFormed(p) || this.copied(m, id)) return 'failed'

      const shown = Date.parse(m.edited_at ?? m.created_at)
      // an older text of the same message than one seen already is a rollback
      const was = this.newest.get(this.versionOf(m)) ?? 0

      if (p.at && p.at > was) this.keepNewest(this.versionOf(m), p.at)

      const late = !!p.at && (Math.abs(p.at - shown) > SKEW || p.at < was)
      // a key in the window between a checked pin and now, see signKey
      const pin = this.state.pins[m.user_id]
      const unchecked =
        m.user_id === me
          ? !this.keys.some((h) => h.kid === e.kid)
          : !!pin?.verified && !(pin.signs?.[e.kid] ?? pin.kid === e.kid)

      return { ...p, ...(late && { late }), ...(unchecked && { unchecked }) }
    } catch {
      return 'failed'
    }
  }

  // newest is the latest sealed time seen for each message, by its signed
  // sender and client_id, not the id the server gives. Kept on this device, so
  // an old text shown after a reload is still caught.
  private versionOf(m: Message) {
    return m.user_id + ':' + m.client_id
  }

  // ponytail: the last 5000 messages, keep more if older edits matter
  private keepNewest(id: string, at: number) {
    this.newest.delete(id)
    this.newest.set(id, at)

    for (const old of this.newest.keys()) {
      if (this.newest.size <= 5000) break

      this.newest.delete(old)
    }

    clearTimeout(this.saving)
    this.saving = setTimeout(() => {
      const me = this.app.me

      if (me) void this.write(NEWEST + me.id, [...this.newest])
    }, 1000)
  }

  // wellFormed: only a plain text this app can draw. A member could seal
  // anything; one bad value must not break the conversation for everyone.
  private wellFormed(p: unknown): p is Plain {
    if (!p || typeof p !== 'object') return false

    const { body, files, at } = p as Plain
    // no longer than a message may be: the server cannot count inside it
    const max = this.app.me?.limits?.['message.max_chars'] ?? 20_000

    if (typeof body !== 'string' || body.length > max) return false

    if (at !== undefined && !(Number.isFinite(at) && Math.abs(at) < 1e13)) return false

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
        !b64re.test(f.key) ||
        !b64re.test(f.header)
      )
        return false

      ids.add(f.id)
    }

    return true
  }

  // the first message opened for each sender and client_id. The server keeps one
  // message for a pair, so a second id is a signed message shown again: which one
  // is the copy only the server knows, so neither opens.
  private copied(m: Message, key: string): boolean {
    const pair = m.user_id + ':' + m.client_id
    const first = this.firstOf.get(pair)

    if (!first || (first.id === m.id && !this.twice.has(pair))) {
      this.firstOf.set(pair, { id: m.id, key })

      return false
    }

    this.twice.add(pair)
    this.remember(first.key, 'failed')

    return true
  }

  // keys opened later (the password typed) may open what failed before
  retryFailed() {
    for (const [id, p] of this.openedMap) if (p === 'failed') this.openedMap.delete(id)

    this.opening.clear()
    this.patch({ missing: [], opened: this.state.opened + 1 })
  }

  // unverified: the same checks a message view warns about: an old text shown again, a
  // key not compared yet, or plain text in an encrypted dm
  unverified(m: Message, ch: Channel | undefined): boolean {
    const p = this.plainOf(m)

    if (typeof p !== 'object') return false

    return !!p.late || !!p.unchecked || (!m.e2e && this.wasEncrypted(ch))
  }

  // --- old messages back after a lost password ---

  // requestLost asks, in every encrypted dm with someone else, for the messages
  // of the keys a reset lost. After every login that finds keys lost: the server
  // does not open a request again for a kid it was asked for before.
  async requestLost() {
    const me = this.app.me!
    const mine = this.myKey()

    if (!(await this.read(LOST + me.id, false)) || !mine) return

    let again = false

    for (const ch of Object.values(this.app.channels)) {
      if (ch.kind !== 'dm' || !ch.encrypted || (ch.member_ids ?? []).length < 2) continue

      await this.api.askKeys(ch.id, mine.kid).catch((e) => {
        // a 4xx is an answer; the network or a 5xx is asked again at the next login
        if (!(e instanceof ApiError) || e.status >= 500) again = true
      })
    }

    if (!again) await this.write(LOST + me.id, false)
  }

  // askAgain opens my request in a dm again, when messages stayed locked after it closed.
  async askAgain(channelId: string) {
    await this.api.askKeys(channelId, this.myKey()!.kid, true)
    await this.loadRequests()
  }

  // myCode is what I read to whoever gives my messages back. It comes from the
  // key on this device: a key the server swapped in shows another code to them.
  async myCode(): Promise<string[] | null> {
    const k = this.myKey()

    return k ? (await this.crypto()).restoreCode(k.pub) : null
  }

  // loadRequests: mine and others' open requests, but not ones I turned down or gave to
  async loadRequests() {
    const { requests } = await this.api.keyRequests()
    const me = this.app.me?.id

    this.patch({
      asked: requests.filter((r) => r.user_id === me).map((r) => r.channel_id),
      requests: requests.filter((r) => r.user_id !== me),
    })
  }

  // requestClosed: given back or turned down. Mine opens what failed before.
  requestClosed(channelId: string, userId: string): boolean {
    this.patch({
      requests: this.state.requests.filter(
        (r) => !(r.channel_id === channelId && r.user_id === userId),
      ),
    })

    if (userId !== this.app.me?.id) return false

    this.patch({ asked: this.state.asked.filter((id) => id !== channelId) })
    this.retryFailed()

    return true
  }

  // decline hides someone's request from me, turned down or given back. It ends
  // for everyone only once every other member did.
  async decline(r: KeyRequest) {
    await this.api.endKeyRequest(r.channel_id, r.user_id)
    this.requestClosed(r.channel_id, r.user_id)
  }

  // closeMine ends my request in a dm for everyone: my messages are back.
  async closeMine(channelId: string) {
    await this.api.endKeyRequest(channelId, this.app.me!.id)
  }

  // giveBack checks the code the requester read out, then seals every message
  // key of the dm I hold again to their new key. false when the code is wrong.
  async giveBack(r: KeyRequest, code: string, progress: (n: number) => void): Promise<boolean> {
    const c = await this.crypto()
    const me = this.app.me!.id
    // a request is always for the newest key, which the user list has; and only
    // from a member of this dm
    const k = this.app.users[r.user_id]?.key
    const ch = this.app.channels[r.channel_id]

    if (!ch?.member_ids?.includes(r.user_id) || this.othersListed(ch)) return false

    if (!k || k.kid !== r.kid || c.restoreCode(k).join('') !== code.replace(/\D/g, '')) return false

    await this.trust(r.user_id, true, k)
    let after = '0'
    let done = 0

    for (;;) {
      const page = await this.api.missingKeys(r.channel_id, {
        user_id: r.user_id,
        kid: r.kid,
        after,
      })
      const keys: { message_id: string; enc: string }[] = []

      for (const m of page.messages) {
        // only what the sender sealed to them once comes back; not what they were never sent
        if (!m.e2e || !m.e2e.keys.some((x) => x.user_id === r.user_id)) continue

        // checked for this dm, whatever channel the server says it is in
        const w = {
          channel_id: r.channel_id,
          parent_id: m.parent_id,
          client_id: m.client_id,
          sender_id: m.user_id,
        }
        // nothing goes out on the word of the server alone: a key of mine I do not hold
        const vouched = m.user_id !== me || this.keys.some((h) => h.kid === m.e2e!.kid)
        const sign = vouched ? await this.signKey(m.user_id, m.e2e.kid) : undefined
        const enc = sign && c.reseal(m.e2e, w, sign, this.keys, me, k.box)

        if (enc) keys.push({ message_id: m.id, enc })
      }

      if (keys.length) {
        await this.api.giveKeys(r.channel_id, { user_id: r.user_id, kid: r.kid, keys })
      }

      done += keys.length
      progress(done)

      if (!page.has_more || !page.messages.length) break

      after = page.messages.at(-1)!.id
    }

    await this.decline(r)

    return true
  }

  // --- pins: trust on first use, and codes checked by hand ---

  // loadPins joins the pins the server keeps, which open with any key of mine,
  // with this device's copy, and puts back on the server what it lacks.
  // Until it ends nobody new is pinned: a swapped key would pass as a first sight.
  //
  // The blob names the kid it is sealed to. One this device holds must open, or
  // the server changed it. No blob at all, or one of a kid a reset lost, looks
  // the same as a server that dropped them: keys taken then are fresh and wait
  // for the user to accept them or compare codes.
  loadPins(): Promise<void> {
    this.pinsSynced = false
    this.patch({ pinsReady: 'no' })

    const run = async () => {
      const me = this.app.me!.id

      this.patch({ pins: mergePins(await this.read(PINS + me, {}), this.state.pins) })
      const c = await this.crypto()
      const { pins } = await this.api.pins()
      let server: Synced = { v: 2, pins: {}, seen: { members: {}, sealed: [] } }
      // "<kid>.<sealed>"; before that only the sealed part
      const [kid, blob] = pins?.includes('.') ? pins.split('.', 2) : ['', pins]
      const keys = kid ? this.keys.filter((k) => k.kid === kid) : [...this.keys].reverse()
      let got = false

      for (const k of blob ? keys : []) {
        const p = c.openPins(blob!, k) as Synced | Record<string, Pin> | null

        if (p) {
          // before v2 the blob was the pins alone
          server = p.v === 2 ? (p as Synced) : { ...server, pins: p as Record<string, Pin> }
          got = true
          break
        }
      }

      if (kid && keys.length && !got) throw new Error('my pins do not open with my key')

      // an empty blob this device saved while fresh is still fresh after a reload
      const none = !Object.keys(this.state.pins).length && !Object.keys(server.pins).length

      this.seen = mergeSeen(server.seen, this.seen)
      this.pinsSynced = true
      this.patch({
        pinsFresh: none && (!got || !!server.fresh),
        pins: mergePins(server.pins, this.state.pins),
        pinsReady: 'yes',
      })
      void this.write(SEALED + me, this.seen)

      if (
        JSON.stringify([this.state.pins, this.seen]) !== JSON.stringify([server.pins, server.seen])
      )
        await this.savePins()
      else await this.write(PINS + me, this.state.pins)
    }
    const now = run()

    this.pinsLoaded = now
    now.catch(() => {
      if (this.pinsLoaded === now) this.patch({ pinsReady: 'failed' })
    })

    return now
  }

  private async savePins() {
    await this.write(PINS + this.app.me!.id, this.state.pins)
    const me = this.myKey()

    if (!me || !this.pinsSynced) return

    const fresh = this.state.pinsFresh || undefined
    const sealed = (await this.crypto()).sealPins(
      { v: 2, pins: this.state.pins, seen: this.seen, fresh } satisfies Synced,
      me,
    )

    await this.api.putPins(me.kid + '.' + sealed)
  }

  // pinOf is my pin for someone. The first time, it takes their key and every
  // older one the server lists now: trust on first use, for the history too.
  private async pinOf(userId: string): Promise<Pin | undefined> {
    await (this.pinsLoaded ?? this.loadPins()).catch(() => {})

    if (this.state.pins[userId]) return this.state.pins[userId]

    if (this.state.pinsReady !== 'yes') return undefined

    if (!this.pinning.has(userId)) {
      const p = (async () => {
        const k = this.app.users[userId]?.key

        if (!k || !isKid(k.kid)) return undefined

        const signs: Record<string, string> = {}

        // without the history only older messages stay shut
        for (const h of await this.historyOf(userId).catch(() => []))
          if (kidCmp(h.kid, k.kid) < 0) signs[h.kid] = h.sign

        signs[k.kid] = k.sign
        const fresh = this.state.pinsFresh || undefined
        const pin: Pin = { kid: k.kid, box: k.box, sign: k.sign, verified: false, signs, fresh }

        this.patch({ pins: { ...this.state.pins, [userId]: pin } })
        await this.savePins().catch(() => {})

        return pin
      })()

      this.pinning.set(userId, p)
      p.finally(() => this.pinning.delete(userId)).catch(() => {})
    }

    return this.pinning.get(userId)
  }

  private others(ch: Channel): string[] {
    const { me, users } = this.app

    return (ch.member_ids ?? []).filter((id) => id !== me?.id && users[id]?.key)
  }

  // changed lists the members whose key is not the one I pinned.
  changed(ch: Channel | undefined): string[] {
    if (!ch || ch.kind !== 'dm' || !this.myKey()) return []

    const { users } = this.app

    return this.others(ch).filter((id) => {
      const k = users[id].key!
      const pin = this.state.pins[id]

      return pin && (pin.kid !== k.kid || pin.box !== k.box || pin.sign !== k.sign)
    })
  }

  // pinNew pins the keys of members seen for the first time. Call it when a dm
  // opens and when keys come; it writes state, so not while rendering.
  pinNew(ch: Channel | undefined) {
    if (ch?.kind === 'dm') this.see(ch.id)

    if (!ch || ch.kind !== 'dm' || !this.myKey() || this.state.pinsReady !== 'yes') return

    for (const id of this.others(ch)) if (!this.state.pins[id]) void this.pinOf(id).catch(() => {})
  }

  // unconfirmed lists the members pinned fresh, on a device that had no pins;
  // not the deactivated, who get no messages
  unconfirmed(ch: Channel | undefined): string[] {
    if (!ch || !this.encrypts(ch)) return []

    const moved = this.changed(ch)
    const { users } = this.app

    return this.others(ch).filter(
      (id) => this.state.pins[id]?.fresh && !moved.includes(id) && !users[id]?.deactivated,
    )
  }

  // keyProblem is why an encrypted message cannot go to this dm now. It goes only
  // to keys pinned, and not to a fresh pin nor a checked one that changed until
  // the user says so.
  private keyProblem(ch: Channel): string {
    for (const id of this.others(ch)) {
      const u = this.app.users[id]

      if (u.deactivated) continue

      const pin = this.state.pins[id]

      if (!pin) return `Checking the key of ${u.display_name}…`

      if (pin.fresh)
        return `Accept the key of ${u.display_name} or compare codes above before you write.`

      const k = u.key!

      if (pin.verified && (pin.kid !== k.kid || pin.box !== k.box || pin.sign !== k.sign))
        return this.alarm(
          `The security code of ${u.display_name} changed. Check the new one in the conversation's settings before you write.`,
        )
    }

    return ''
  }

  // trust pins the member's key as it is now; verified when the code was checked.
  // The pin keeps the keys before it. Accepted without a check it also takes
  // those the server lists between the old pin and this one, for their messages;
  // a code checks only the newest key, so a checked pin does not take them.
  //
  // shown is the key whose code the user checked: a key that changed since then
  // is not the one they saw, so nothing is pinned.
  async trust(userId: string, verified: boolean, shown?: PublicKey) {
    const k = this.app.users[userId]?.key

    if (!k || !isKid(k.kid)) return

    if (shown && (shown.kid !== k.kid || shown.box !== k.box || shown.sign !== k.sign)) {
      throw new Error('Their key changed while you checked the code. Compare the new code.')
    }

    const old = await this.pinOf(userId)
    const signs = { ...old?.signs }

    if (old) signs[old.kid] = old.sign

    for (const h of verified ? [] : await this.historyOf(userId)) {
      if ((!isKid(old?.kid) || kidCmp(h.kid, old?.kid) > 0) && kidCmp(h.kid, k.kid) < 0)
        signs[h.kid] = h.sign
    }

    signs[k.kid] = k.sign
    this.patch({
      pins: {
        ...this.state.pins,
        [userId]: { kid: k.kid, box: k.box, sign: k.sign, verified, signs },
      },
    })
    await this.savePins()
  }

  // isVerified: I compared their code, and their key is still that one.
  isVerified(ch: Channel | undefined, userId: string): boolean {
    return !!this.state.pins[userId]?.verified && !this.changed(ch).includes(userId)
  }

  // securityCode is the code of my key and theirs, with their key it was made of.
  async securityCode(userId: string): Promise<{ code: string[]; key: PublicKey } | null> {
    const mine = this.myKey()
    const theirs = this.app.users[userId]?.key

    if (!mine || !theirs) return null

    return { code: (await this.crypto()).securityCode(mine.pub, theirs), key: { ...theirs } }
  }
}
