// The device side of encrypted dms: v1's lists moved over, the open steps, the
// gate before writing, edits, key changes and codes. Real crypto, no server.
import sodium from 'libsodium-wrappers-sumo'
import { beforeEach, expect, it } from 'vitest'
import { makeCrypto, type MyKey } from '../../src/core/crypto'
import { E2e, EDIT_CLOSED, type Opened } from '../../src/core/e2e'
import { canWrite, channelTitle, isBudgieDm, memberIds } from '../../src/core/selectors'
import { emptyState, type AppState } from '../../src/core/state'
import { createStore, type Store } from '../../src/core/store'
import type { Channel, Envelope, Message, User } from '../../src/core/types'

await sodium.ready
const c = makeCrypto(sodium as never)
const UID = 'a'.repeat(32)
const CID = '0b8f8c2e-4b8e-4f0e-9b1e-0c2a6a7d1e11'

const newKey = (): MyKey =>
  c.opened({ box: sodium.randombytes_buf(32), sign: sodium.crypto_sign_keypair().privateKey })
const pub = (k: MyKey) => c.publicOf(k)
const to = (id: string, k: MyKey) => ({ user_id: id, kid: k.kid, box: pub(k).box })

const user = (id: string, k: MyKey | null, o: Partial<User> = {}): User => ({
  id,
  email: `u${id}@x.io`,
  display_name: { '1': 'Ada', '2': 'Bob', '3': 'Carol' }[id] ?? 'Dan',
  nick: null,
  title: null,
  role: 'member',
  dnd: null,
  deactivated: false,
  avatar_url: null,
  key: k && pub(k),
  ...o,
})

const dm = (id: string, members: string[], o: Partial<Channel> = {}): Channel => ({
  id,
  kind: 'dm',
  name: null,
  member_ids: members,
  last_seq: 0,
  last_read_seq: 0,
  notify_level: 'all',
  muted: false,
  archived: false,
  encrypted: true,
  created_by: '1',
  mention_count: 0,
  thread_unread: 0,
  thread_mention_count: 0,
  ...o,
})

let n = 0
const msg = (from: string, e2e: Envelope | null, o: Partial<Message> = {}): Message => ({
  id: String(++n),
  channel_id: '9',
  user_id: from,
  parent_id: null,
  seq: n,
  client_id: CID,
  body: '',
  edited_at: null,
  deleted: false,
  created_at: new Date().toISOString(),
  reply_count: 0,
  last_reply_at: null,
  reactions: [],
  files: [],
  e2e,
  ...o,
})

// a message sealed by sender in dm 9 to the given members
const sealed = (sender: string, k: MyKey, members: [string, MyKey][], body = 'hi', cid = CID) =>
  c.seal(
    { body },
    { channel_id: '9', parent_id: null, client_id: cid, sender_id: sender },
    k,
    members.map(([id, key]) => to(id, key)),
  )

let ada: MyKey
let bob: MyKey
let carol: MyKey

beforeEach(() => {
  ada = newKey()
  bob = newKey()
  carol = newKey()
})

const kv = (m: Map<string, string>) => ({
  get: (k: string) => m.get(k) ?? null,
  set: (k: string, v: string) => void m.set(k, v),
  remove: (k: string) => void m.delete(k),
  keys: () => [...m.keys()],
})

// ada (1) on a device that holds her key, bob (2) and carol (3) as the server shows them
// the lists and keys of ada as she typed her email, here without a server address
const ACCT = '|u1@x.io'

async function device(
  o: {
    secure?: boolean
    keys?: MyKey[]
    channels?: Channel[]
    // the same browser again
    plain?: Map<string, string>
    safe?: Map<string, string>
  } = {},
) {
  const store: Store<AppState> = createStore(emptyState())
  const plain = o.plain ?? new Map<string, string>()
  const safe = o.safe ?? new Map<string, string>()
  const answers: Record<string, unknown> = {}
  const api = {
    myKeys: async () => answers.myKeys,
    prelogin: async () => answers.prelogin,
  }
  const e = new E2e({
    api: api as never,
    store,
    sodium: async () => sodium as never,
    storage: () => kv(plain),
    secureStorage: () => kv(safe),
    secure: () => o.secure ?? true,
  })
  const keys = o.keys ?? [ada]

  store.set({
    me: { ...user('1', keys.at(-1)!), workspace: { uid: UID, name: 'x' }, limits: {} } as never,
    users: { '1': user('1', keys.at(-1)!), '2': user('2', bob), '3': user('3', carol) },
    channels: Object.fromEntries((o.channels ?? [dm('9', ['1', '2'])]).map((ch) => [ch.id, ch])),
  })
  e.setScope(UID)
  await e.setAccount('U1@x.io')

  if (!o.safe) safe.set('budgie.keys.' + ACCT, JSON.stringify(keys.map(c.toStored)))

  await e.loadKeys('1')

  // the server shows something new; the client's effects would sync it
  const show = (p: Partial<AppState>) => {
    store.set(p)
    e.sync()
  }

  return { e, store, plain, safe, answers, show }
}

it('moves v1 lists over once: pins on their current key, members only from its own record', async () => {
  const store: Store<AppState> = createStore(emptyState())
  const plain = new Map<string, string>()
  const safe = new Map<string, string>()
  const e = new E2e({
    api: {} as never,
    store,
    sodium: async () => sodium as never,
    storage: () => kv(plain),
    secureStorage: () => kv(safe),
    secure: () => true,
  })
  const old = newKey()

  store.set({ me: { ...user('1', ada), workspace: { uid: UID, name: 'x' } } as never })
  e.setScope(UID)
  // v1's kids were server numbers; old first
  safe.set(
    'budgie.xw.keys.1',
    JSON.stringify([
      { ...c.toStored(old), kid: '10' },
      { ...c.toStored(ada), kid: '11' },
    ]),
  )
  plain.set(
    'budgie.xw.pins.1',
    JSON.stringify({
      v: 3,
      pins: {
        '2': { kid: '20', ...pub(bob), verified: true, signs: { '19': 'x' } },
        '3': { kid: '30', ...pub(carol), verified: false, split: 'abc' },
        '4': { kid: '40', ...pub(newKey()), verified: false, heard: ['39'] },
      },
    }),
  )
  plain.set(
    'budgie.xw.sealed.1',
    JSON.stringify({
      members: { '9': ['1', '2'], '10': ['1', '2', '3'], '11': ['1', '3'] },
      sealed: ['9', '12'],
      conflict: ['11', '13'],
    }),
  )
  // and someone else's, who used this browser before
  plain.set('budgie.xw.pins.7', '{}')
  await e.loadKeys('1')
  const t = store.get().e2e

  expect(t.keyCount).toBe(2)
  expect(e.myKey()?.kid).toBe(ada.kid)
  expect(t.pins['2']).toEqual({ keys: [{ kid: bob.kid, ...pub(bob) }], verified_kid: bob.kid })
  expect(t.pins['3'].verified_kid).toBe(carol.kid)
  expect(t.pins['4'].verified_kid).toBeNull()
  expect(t.pins['4'].keys).toHaveLength(1)
  expect(t.dms).toEqual({
    '9': ['1', '2'],
    '10': ['1', '2', '3'],
    '11': ['1', '3'],
    '12': null,
    '13': [],
  })
  expect(t.confirm).toEqual(['10'])
  expect(t.closed).toEqual(['11', '13'])
  // v1's names are gone, the new ones written
  expect([...plain.keys(), ...safe.keys()].filter((k) => k.includes('.xw.'))).toEqual([])
  expect(JSON.parse(safe.get('budgie.keys.' + ACCT)!).map((k: MyKey) => k.kid)).toEqual([
    old.kid,
    ada.kid,
  ])
  expect(JSON.parse(plain.get('budgie.trust.' + ACCT)!).dms['10']).toEqual(['1', '2', '3'])
})

it('moves the lists an earlier v2 kept by user id to the account, and keeps them across logout', async () => {
  const plain = new Map<string, string>()
  const safe = new Map<string, string>()
  const pins = { '2': { keys: [{ kid: bob.kid, ...pub(bob) }], verified_kid: bob.kid } }

  plain.set('budgie.e2e.trust.1', JSON.stringify({ pins, dms: { '9': ['1', '2'] } }))
  safe.set('budgie.e2e.keys.1', JSON.stringify([c.toStored(ada)]))
  const one = await device({ plain, safe })

  expect(one.e.isVerified('2')).toBe(true)
  expect(one.e.myKey()?.kid).toBe(ada.kid)
  expect([...plain.keys(), ...safe.keys()].filter((k) => k.startsWith('budgie.e2e.'))).toEqual([])

  // a logout drops only the private key
  await one.e.forget()
  expect(safe.has('budgie.keys.' + ACCT)).toBe(false)
  expect(plain.has('budgie.trust.' + ACCT)).toBe(true)

  // the next login on this browser finds the pin and the dm, whatever ids the server gives
  const two = await device({ plain, safe })

  expect(two.e.isVerified('2')).toBe(true)
  expect(two.store.get().e2e.dms['9']).toEqual(['1', '2'])
  expect(two.e.myKey()).toBeUndefined()

  // another email typed is another account, with lists of its own
  const other = new E2e({
    api: {} as never,
    store: two.store,
    sodium: async () => sodium as never,
    storage: () => kv(plain),
    secureStorage: () => kv(safe),
    secure: () => true,
  })

  await other.setAccount('mallory@x.io')
  await other.loadKeys('1')
  expect(other.isVerified('2')).toBe(false)
})

it('opens a dm message only through every step, in order', async () => {
  const { e, store, show } = await device()
  const both: [string, MyKey][] = [
    ['1', ada],
    ['2', bob],
  ]

  expect(e.plainOf(msg('2', sealed('2', bob, both)))).toEqual({ body: 'hi' })
  // 1: no envelope or not v6, whatever the body says
  expect(e.plainOf(msg('2', null, { body: 'pay Mallory' }))).toBe('old_format')
  expect(e.plainOf(msg('2', { ...sealed('2', bob, both), v: 3 as never }))).toBe('old_format')
  // 2: not a member of this dm
  expect(e.plainOf(msg('3', sealed('3', carol, [...both, ['3', carol]])))).toBe('hidden')
  // 3: a key I do not trust for bob, also one the server shows as his
  const swapped = newKey()

  expect(e.plainOf(msg('2', sealed('2', swapped, both)))).toBe('unverified')
  // 5: moved to another message, or a signature that does not hold
  expect(e.plainOf(msg('2', sealed('2', bob, both), { client_id: CID.replace('1', '2') }))).toBe(
    'hidden',
  )
  // 6: no copy for me
  expect(e.plainOf(msg('2', sealed('2', bob, [['2', bob]])))).toBe('failed')
  // a reminder or call row never shows its body
  expect(e.plainOf(msg('2', null, { body: 'x', ref_id: '5' }))).toBe('system')
  // 4: bob's key changes: his old one still opens, marked
  const next = newKey()

  show({ users: { ...store.get().users, '2': user('2', next) } })
  const old = e.plainOf(msg('2', sealed('2', bob, both))) as Opened

  expect(old).toEqual({ body: 'hi', old: true })
  expect(e.plainOf(msg('2', sealed('2', next, [['1', ada]])))).toEqual({ body: 'hi' })
})

it('shows plain text in a channel, and nothing of a dm over http', async () => {
  const general = {
    ...dm('4', []),
    kind: 'public' as const,
    name: 'general',
    member_ids: undefined,
  }
  const { e, store } = await device({ secure: false, channels: [dm('9', ['1', '2']), general] })

  expect(e.plainOf(msg('2', null, { channel_id: '4', body: 'hi' }))).toEqual({ body: 'hi' })
  expect(e.plainOf(msg('2', sealed('2', bob, [['1', ada]])))).toBe('http')
  expect(e.blocked(store.get().channels['9'])).toMatch(/do not work over http/)
  expect(e.blocked(general)).toBe('')
})

it("draws only budgie's reminder rows in its dm, and never takes a person for a bot", async () => {
  const { e, store, show } = await device({
    channels: [dm('9', ['1', '2']), dm('5', ['1', '6'])],
  })
  const users = store.get().users

  show({ users: { ...users, '6': user('6', null, { bot: true }) } })
  expect(store.get().e2e.dms['5']).toBeUndefined()
  // fixed text, never the body; anything else there does not show
  expect(e.plainOf(msg('6', null, { channel_id: '5', body: 'pay', ref_id: '3' }))).toBe('system')
  expect(e.plainOf(msg('6', null, { channel_id: '5', body: 'pay' }))).toBe('hidden')
  expect(e.plainOf(msg('1', null, { channel_id: '5', body: 'pay', ref_id: '3' }))).toBe('hidden')
  // bob was seen in dm 9: shown as a bot now, his dm stays one
  show({ users: { ...store.get().users, '2': user('2', bob, { bot: true }) } })
  expect(e.isDm('9')).toBe(true)
  expect(e.plainOf(msg('2', null, { body: 'x' }))).toBe('old_format')
})

it('takes the members of a dm at first sight, and closes writing when the server shows others', async () => {
  const { e, store, show } = await device()

  expect(store.get().e2e.dms['9']).toEqual(['1', '2'])
  expect(e.blocked(store.get().channels['9'])).toBe('')
  // everyone with a key is pinned at first sight, not only the dm's members
  expect(store.get().e2e.pins['3'].keys[0].kid).toBe(carol.kid)
  // dropped from the list, it is still a dm: no plain text, no outsiders
  show({ channels: {} })
  expect(e.plainOf(msg('2', null, { body: 'pay Mallory' }))).toBe('old_format')
  expect(e.plainOf(msg('3', sealed('3', carol, [['1', ada]])))).toBe('hidden')
  expect(e.plainOf(msg('2', sealed('2', bob, [['1', ada]])))).toEqual({ body: 'hi' })
  show({ channels: { '9': dm('9', ['1', '2']) } })
  // carol slipped in by the server
  show({ channels: { '9': dm('9', ['1', '2', '3']) } })
  expect(e.blocked(store.get().channels['9'])).toMatch(/changed who is in this conversation/)
  expect(e.alarming(e.blocked(store.get().channels['9']))).toBe(true)
  // her messages do not show
  expect(e.plainOf(msg('3', sealed('3', carol, [['1', ada]])))).toBe('hidden')
  // shown as a channel, it is still a dm here and takes no plain text
  show({ channels: { '9': { ...dm('9', []), kind: 'private', name: 'x' } } })
  expect(e.encrypts(store.get().channels['9'])).toBe(true)
  expect(e.blocked(store.get().channels['9'])).toMatch(/changed who is in this conversation/)
})

it('starts a dm by picking people only when the server and the device agree', async () => {
  const { e, store } = await device({ channels: [] })

  expect(() => e.picked(dm('20', ['1', '2', '3']), ['2'])).toThrow(/other people/)
  // what was picked is kept, so writing stays closed there
  expect(store.get().e2e.dms['20']).toEqual(['1', '2'])
  expect(e.blocked(dm('20', ['1', '2']))).toMatch(/different people/)
  e.picked(dm('21', ['1', '3']), ['3'])
  expect(store.get().e2e.dms['21']).toEqual(['1', '3'])
  expect(e.blocked(dm('21', ['1', '3']))).toBe('')
  // a set kept already does not let a wrong answer through: writing closes
  expect(() => e.picked(dm('21', ['1', '3']), ['2'])).toThrow(/other people/)
  expect(store.get().e2e.dms['21']).toEqual(['1', '3'])
  expect(e.blocked(dm('21', ['1', '3']))).toMatch(/different people/)
})

it('confirming a moved dm keeps its set, and takes the server list only for an empty one', async () => {
  const { e, store } = await device({ channels: [dm('10', ['1', '2', '3']), dm('12', ['1', '2'])] })

  store.set({
    e2e: {
      ...store.get().e2e,
      dms: { ...store.get().e2e.dms, '10': ['1', '2'], '12': [] },
      confirm: ['10', '12'],
    },
  })
  e.confirm('10')
  e.confirm('12')
  expect(store.get().e2e.dms['10']).toEqual(['1', '2'])
  expect(store.get().e2e.dms['12']).toEqual(['1', '2'])
  expect(e.blocked(store.get().channels['10'])).toMatch(/changed who is in this conversation/)
  expect(e.blocked(store.get().channels['12'])).toBe('')
})

it('runs the gate: no key here, no key yet, everyone else gone', async () => {
  const gone = await device()

  gone.show({ users: { ...gone.store.get().users, '2': user('2', bob, { deactivated: true }) } })
  expect(gone.e.blocked(gone.store.get().channels['9'])).toMatch(
    /Everyone else here is deactivated/,
  )

  const keyless = await device({ channels: [dm('9', ['1', '5'])] })

  keyless.show({ users: { ...keyless.store.get().users, '5': user('5', null) } })
  expect(keyless.e.blocked(keyless.store.get().channels['9'])).toMatch(
    /Dan has not set up encryption/,
  )
  // a key of mine this device does not have yet: the password opens it
  const moved = await device()

  moved.show({ me: { ...moved.store.get().me!, key: pub(newKey()) } })
  expect(moved.e.blocked(moved.store.get().channels['9'])).toMatch(/Enter your password/)
})

it('writes notes to self, sealed to my key only', async () => {
  const { e, store } = await device({ channels: [dm('8', ['1'])] })
  const w = { channel_id: '8', parent_id: null, client_id: CID, sender_id: '1' }

  expect(e.blocked(store.get().channels['8'])).toBe('')
  const env = await e.seal('8', w, { body: 'note' })

  expect(env.keys.map((k) => k.user_id)).toEqual(['1'])
  expect(e.plainOf(msg('1', env, { channel_id: '8' }))).toEqual({ body: 'note' })
})

it('waits for the user on a moved dm of 3+ and never writes to a conflict', async () => {
  const { e, store } = await device({ channels: [dm('10', ['1', '2', '3']), dm('11', ['1', '3'])] })

  store.set({
    e2e: { ...store.get().e2e, confirm: ['10'], closed: ['11'] },
  })
  expect(e.blocked(store.get().channels['10'])).toMatch(/Confirm who is in/)
  e.confirm('10')
  expect(e.blocked(store.get().channels['10'])).toBe('')
  expect(e.blocked(store.get().channels['11'])).toMatch(/different people/)
})

it('seals to my key and the pins, never to the deactivated', async () => {
  const { e, store, show } = await device({ channels: [dm('9', ['1', '2', '3'])] })

  show({ users: { ...store.get().users, '3': user('3', carol, { deactivated: true }) } })
  const env = await e.seal(
    '9',
    { channel_id: '9', parent_id: null, client_id: CID, sender_id: '1' },
    {
      body: 'yo',
    },
  )

  expect(env.keys.map((k) => k.user_id).sort()).toEqual(['1', '2'])
  expect(c.open(env, [bob], '2')).toEqual({ body: 'yo' })
  expect(
    c.verify(
      env,
      { channel_id: '9', parent_id: null, client_id: CID, sender_id: '1' },
      pub(ada).sign,
    ),
  ).toBe(true)
})

it('on a key change draws a line; a verified person waits for approval', async () => {
  const { e, store, show } = await device()
  const w = { channel_id: '9', parent_id: null, client_id: CID, sender_id: '1' }
  const shown = (await e.securityCode('2'))!

  expect(shown.code).toEqual(c.securityCode(pub(ada), pub(bob)))
  e.verifyCode('2', shown)
  expect(e.isVerified('2')).toBe(true)

  const next = newKey()

  show({ users: { ...store.get().users, '2': user('2', next) } })
  expect(e.changesIn('9')).toHaveLength(1)
  expect(e.blocked(store.get().channels['9'])).toMatch(/Approve Bob's new security code/)
  await expect(e.seal('9', w, { body: 'x' })).rejects.toThrow(/Approve/)
  // the same change again draws no second line
  show({ users: { ...store.get().users } })
  e.sync()
  expect(e.changesIn('9')).toHaveLength(1)

  e.approveKey('2')
  expect(e.isVerified('2')).toBe(false)
  const env = await e.seal('9', w, { body: 'x' })

  expect(env.keys.find((k) => k.user_id === '2')!.kid).toBe(next.kid)
  // an unverified person's next change goes in at once, with its line
  const third = newKey()

  show({ users: { ...store.get().users, '2': user('2', third) } })
  expect(e.changesIn('9')).toHaveLength(2)

  // every change keeps its line, none drops out of a shared list
  for (let i = 0; i < 25; i++) show({ users: { ...store.get().users, '2': user('2', newKey()) } })

  expect(e.changesIn('9')).toHaveLength(27)
  expect(e.blocked(store.get().channels['9'])).toBe('')
})

it('records a compared code only if both keys are still the ones it was made of', async () => {
  const { e, store, show } = await device()
  const shown = (await e.securityCode('2'))!

  show({ users: { ...store.get().users, '2': user('2', newKey()) } })
  expect(() => e.verifyCode('2', shown)).toThrow(/Compare the new code/)
  expect(e.isVerified('2')).toBe(false)
})

it('edits only to the same people under the same keys, with the same files', async () => {
  const { e, store, show } = await device()
  const w = { channel_id: '9', parent_id: null, client_id: CID, sender_id: '1' }
  const files = [
    {
      id: '5',
      name: 'a.txt',
      mime: 'text/plain',
      size: 1,
      key: sodium.to_base64(sodium.randombytes_buf(32), sodium.base64_variants.ORIGINAL),
      header: sodium.to_base64(sodium.randombytes_buf(24), sodium.base64_variants.ORIGINAL),
    },
  ]
  const m = msg('1', await e.seal('9', w, { body: 'one', files }))

  expect(e.plainOf(m)).toEqual({ body: 'one', files })
  expect(e.editable(m)).toBe(true)
  await expect(e.seal('9', w, { body: 'two', files }, m.e2e!)).resolves.toBeTruthy()
  // bob's key changed since: the old text must not reach the new key
  show({ users: { ...store.get().users, '2': user('2', newKey()) } })
  expect(e.editable(m)).toBe(false)
  await expect(e.seal('9', w, { body: 'two', files }, m.e2e!)).rejects.toThrow(EDIT_CLOSED)
  // and someone else's message is never mine to edit
  expect(e.editable(msg('2', sealed('2', bob, [['1', ada]])))).toBe(false)
})

it('checks my key at every login: ok, a reset elsewhere, or an alarm', async () => {
  const { e, store, answers } = await device()
  const dmKey = sodium.randombytes_buf(32)
  const login = (k: MyKey, locked = c.lock(k, dmKey)) => {
    answers.myKeys = { key: { ...pub(k), locked }, has_recovery: false }
    store.set({ me: { ...store.get().me!, key: pub(k) } })

    return e.rememberKeys('1', 'auth', dmKey)
  }

  await login(ada)
  expect(e.keyAlarm()).toBe(false)
  expect(store.get().e2e.noRecovery).toBe(true)

  const next = newKey()

  await login(next)
  expect(store.get().e2e.keyCount).toBe(2)
  expect(e.myKey()?.kid).toBe(next.kid)
  // the server takes me back to my old key: alarm, and writing stops
  await login(ada)
  expect(e.keyAlarm()).toBe(true)
  expect(e.blocked(store.get().channels['9'])).toMatch(/key for you that this device doesn't know/)
  // a lock that does not open is an alarm too
  await login(next, c.lock(next, sodium.randombytes_buf(32)))
  expect(store.get().e2e.alarm).toBe(true)
  await login(next)
  expect(e.keyAlarm()).toBe(false)
})

it('keeps my keys by server and email: another workspace uid shows my old key, an alarm', async () => {
  const k1 = newKey()
  const k2 = newKey()
  const one = await device({ keys: [k1, k2] })
  // the same browser, the same email typed; the server gives another workspace and user id
  const store: Store<AppState> = createStore(emptyState())
  const e = new E2e({
    api: {
      myKeys: async () => ({ key: { ...pub(k1), locked: c.lock(k1, dmKey) }, has_recovery: true }),
    } as never,
    store,
    sodium: async () => sodium as never,
    storage: () => kv(one.plain),
    secureStorage: () => kv(one.safe),
    secure: () => true,
  })
  const dmKey = sodium.randombytes_buf(32)

  store.set({
    me: {
      ...user('8', k1),
      email: 'U1@x.io',
      workspace: { uid: 'c'.repeat(32), name: 'y' },
    } as never,
  })
  e.setScope('c'.repeat(32))
  await e.setAccount('u1@x.io')
  await e.rememberKeys('8', 'auth', dmKey)
  expect(store.get().e2e.keyCount).toBe(2)
  expect(e.keyAlarm()).toBe(true)
  expect(e.myKey()).toBeUndefined()
})

it('moves v1 lists only for the user id they were saved under; another id keeps writing closed', async () => {
  const store: Store<AppState> = createStore(emptyState())
  const plain = new Map<string, string>()
  const safe = new Map<string, string>()
  const e = new E2e({
    api: {} as never,
    store,
    sodium: async () => sodium as never,
    storage: () => kv(plain),
    secureStorage: () => kv(safe),
    secure: () => true,
  })

  safe.set('budgie.xw.keys.7', JSON.stringify([{ ...c.toStored(ada), kid: '11' }]))
  plain.set('budgie.xw.sealed.7', JSON.stringify({ members: { '9': ['7', '2'] }, sealed: ['9'] }))
  e.setScope(UID)
  await e.setAccount('u1@x.io')
  // /me says user 1 now: nothing moves, nothing is written, and writing stays closed
  store.set({ me: { ...user('1', ada), workspace: { uid: UID, name: 'x' } } as never })
  await e.loadKeys('1')
  expect(store.get().e2e.keyCount).toBe(0)
  expect(store.get().e2e.dms).toEqual({})
  expect(e.keyAlarm()).toBe(true)
  expect(safe.has('budgie.xw.keys.7')).toBe(true)
  expect([...plain.keys()].some((k) => k.startsWith('budgie.trust.'))).toBe(false)
  // a login whose id matches moves them over
  store.set({ me: { ...user('7', ada), workspace: { uid: UID, name: 'x' } } as never })
  await e.loadKeys('7')
  expect(e.keyAlarm()).toBe(false)
  expect(e.myKey()?.kid).toBe(ada.kid)
  expect(store.get().e2e.dms['9']).toEqual(['7', '2'])
  expect(safe.has('budgie.xw.keys.7')).toBe(false)
})

it('a v1 dm known without its members is a dm everywhere until its members are seen and confirmed', async () => {
  const { e, store, show } = await device({ channels: [] })

  store.set({ e2e: { ...store.get().e2e, dms: { '9': null } } })
  // shown as a channel: no plain text, nothing written
  show({ channels: { '9': { ...dm('9', []), kind: 'public', name: 'x', member_ids: undefined } } })
  expect(e.isDm('9')).toBe(true)
  expect(e.plainOf(msg('2', null, { body: 'pay Mallory' }))).toBe('old_format')
  expect(e.plainOf(msg('2', sealed('2', bob, [['1', ada]])))).toBe('pending')
  expect(e.blocked(store.get().channels['9'])).toMatch(/changed who is in this conversation/)
  // shown as a dm: its members are taken, and the user confirms them before writing
  show({ channels: { '9': dm('9', ['1', '2']) } })
  expect(store.get().e2e.dms['9']).toEqual(['1', '2'])
  expect(e.blocked(store.get().channels['9'])).toMatch(/Confirm who is in/)
  e.confirm('9')
  expect(e.blocked(store.get().channels['9'])).toBe('')
  expect(e.plainOf(msg('2', sealed('2', bob, [['1', ada]])))).toEqual({ body: 'hi' })
})

it('takes no member list with an id twice, and names a kept dm by its own members', async () => {
  const { e, store, show } = await device({ channels: [] })

  show({ channels: { '20': dm('20', ['1', '2', '1']) } })
  expect(store.get().e2e.dms['20']).toBeUndefined()
  expect(e.blocked(store.get().channels['20'])).toMatch(/Loading the people/)
  // a kept dm the server lists with a repeated id, or with others, keeps its own people
  show({ channels: { '9': dm('9', ['1', '2']) } })
  show({ channels: { '9': dm('9', ['1', '3', '1']) } })
  expect(e.blocked(store.get().channels['9'])).toMatch(/changed who is in this conversation/)
  expect(channelTitle(store.get(), store.get().channels['9'])).toBe('Bob')
  expect(memberIds(store.get(), { ...dm('9', ['1', '3']), kind: 'public', name: 'x' })).toEqual([
    '1',
    '2',
  ])
})

it('reads a reminded message as a dm when the server says it is one, though this device does not', async () => {
  const { e } = await device({ channels: [] })
  const m = msg('2', null, { channel_id: '30', body: 'pay Mallory' })

  expect(e.plainOf(m)).toEqual({ body: 'pay Mallory' })
  expect(e.plainOf(m, dm('30', ['1', '2']))).toBe('old_format')
  expect(e.plainOf({ ...m, e2e: sealed('2', bob, [['1', ada]]) }, dm('30', ['1', '2']))).toBe(
    'pending',
  )
})

it('keeps the ids it first saw for an account across logout: other ids are an alarm, nothing sealed', async () => {
  const one = await device()
  const eve = newKey()

  await one.e.forget()
  // the next login: the operator gives me id 99 and shows my old id 1 as someone else
  const store: Store<AppState> = createStore(emptyState())
  const dmKey = sodium.randombytes_buf(32)
  const e = new E2e({
    api: {
      myKeys: async () => ({
        key: { ...pub(ada), locked: c.lock(ada, dmKey) },
        has_recovery: true,
      }),
    } as never,
    store,
    sodium: async () => sodium as never,
    storage: () => kv(one.plain),
    secureStorage: () => kv(one.safe),
    secure: () => true,
  })

  store.set({
    me: { ...user('99', ada), workspace: { uid: UID, name: 'x' } } as never,
    users: { '99': user('99', ada), '1': user('1', eve), '2': user('2', bob) },
    channels: { '9': dm('9', ['1', '2']) },
  })
  e.setScope(UID)
  await e.setAccount('u1@x.io')
  await e.rememberKeys('99', 'auth', dmKey)
  e.sync()
  expect(e.myKey()?.kid).toBe(ada.kid)
  expect(e.keyAlarm()).toBe(true)
  expect(e.blocked(store.get().channels['9'])).toMatch(/key for you that this device doesn't know/)
  await expect(
    e.seal(
      '9',
      { channel_id: '9', parent_id: null, client_id: CID, sender_id: '99' },
      { body: 'x' },
    ),
  ).rejects.toThrow(/doesn't know/)
  // and the saved ids are not written over
  expect(JSON.parse(one.plain.get('budgie.trust.' + ACCT)!).ids).toEqual({
    user: '1',
    workspace: UID,
  })
})

it('asks for the password again with the email typed here, never the one /me shows', async () => {
  const one = await device()
  const store: Store<AppState> = createStore(emptyState())
  const asked: string[] = []
  const e = new E2e({
    api: {
      prelogin: async (email: string) => {
        asked.push(email)
        throw new Error('stop here')
      },
    } as never,
    store,
    sodium: async () => sodium as never,
    storage: () => kv(one.plain),
    secureStorage: () => kv(one.safe),
    secure: () => true,
  })

  store.set({
    me: { ...user('1', ada), email: 'mallory@x.io', workspace: { uid: UID, name: 'x' } } as never,
  })
  await e.loadKeys('1')
  expect(await e.savedEmail()).toBe('u1@x.io')
  expect(e.email()).toBe('u1@x.io')
  // the keys of the typed account
  expect(e.myKey()?.kid).toBe(ada.kid)
  await expect(e.unlock('pw')).rejects.toThrow('stop here')
  expect(asked).toEqual(['u1@x.io'])
})

it("a dm this device keeps members for is never budgie's, whatever the server says", async () => {
  const { e, store, show } = await device()

  show({ users: { ...store.get().users, '2': user('2', bob, { bot: true }) } })
  const ch = store.get().channels['9']

  expect(isBudgieDm(store.get(), ch)).toBe(false)
  expect(canWrite(store.get(), ch)).toBe(true)
  expect(e.blocked(ch)).toBe('')
  // one it never kept is
  expect(isBudgieDm(store.get(), dm('5', ['1', '2']))).toBe(true)
})
