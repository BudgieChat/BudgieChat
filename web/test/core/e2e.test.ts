import sodium from 'libsodium-wrappers-sumo'
import { beforeEach, expect, it, vi } from 'vitest'
import { Api } from '../../src/core/api'
import { Auth } from '../../src/core/auth'
import { KDF, makeCrypto } from '../../src/core/crypto'
import { E2e, mergePins } from '../../src/core/e2e'
import { emptyState, type AppState } from '../../src/core/state'
import { createStore } from '../../src/core/store'
import type { Envelope, Message, PublicKey } from '../../src/core/types'

await sodium.ready
const c = makeCrypto(sodium as never)

// the server as these tests want it: answers by "METHOD path"
const server = {
  answers: {} as Record<string, unknown>,
  sent: {} as Record<string, unknown>,
}
const fetchIt = async (url: string, init: { method: string; body?: unknown }) => {
  const key = `${init.method} ${url.replace('/api', '').split('?')[0]}`

  server.sent[key] = init.body === undefined ? undefined : JSON.parse(init.body as string)
  const a = server.answers[key]

  if (a instanceof Error) throw a

  return {
    ok: true,
    status: a === undefined ? 204 : 200,
    statusText: 'OK',
    headers: { get: () => null },
    json: async () => a,
    arrayBuffer: async () => new ArrayBuffer(0),
  }
}

// no storage unless a test says so, like a private window
let mem: Map<string, string> | null = null
let isSecure = false
const need = () => {
  if (!mem) throw new Error('no storage')

  return mem
}
const storage = {
  get: (k: string) => need().get(k) ?? null,
  set: (k: string, v: string) => void need().set(k, v),
  remove: (k: string) => void need().delete(k),
  keys: () => [...need().keys()],
}

const store = createStore<AppState>(emptyState())
const x = new E2e({
  api: new Api({
    server: '',
    token: null,
    device: { platform: 'web', name: 'test' },
    fetch: fetchIt as never,
    form: () => null,
  }),
  store,
  sodium: async () => sodium as never,
  storage: () => storage,
  secureStorage: () => storage,
  secure: () => isSecure,
})

x.setScope('w')

// the state these tests set by hand. Secret keys are private to E2e, so through a cast.
const inner = x as unknown as { keys: unknown[] }
const e2e = new Proxy({} as Record<string, any>, {
  get: (_, k: string) => (k === 'keys' ? inner.keys : (store.get().e2e as any)[k]),
  set: (_, k: string, v) => {
    if (k === 'keys') inner.keys = v
    else store.set({ e2e: { ...store.get().e2e, [k]: v } })

    return true
  },
})
const app = new Proxy({} as Record<string, any>, {
  get: (_, k: string) => (store.get() as any)[k],
  set: (_, k: string, v) => {
    store.set({ [k]: v })

    return true
  },
})

const blocked = x.blocked.bind(x)
const loadKeys = x.loadKeys.bind(x)
const loadPins = x.loadPins.bind(x)
const myCode = x.myCode.bind(x)
const myKey = x.myKey.bind(x)
const pinNew = x.pinNew.bind(x)
const plainOf = x.plainOf.bind(x)
const rememberKeys = x.rememberKeys.bind(x)
const seal = x.seal.bind(x)
const tampered = x.tampered.bind(x)
const trust = x.trust.bind(x)
const unconfirmed = x.unconfirmed.bind(x)
const wasEncrypted = x.wasEncrypted.bind(x)

const keyPair = (kid: string) => ({
  kid,
  box: sodium.crypto_box_keypair().privateKey,
  sign: sodium.crypto_sign_keypair().privateKey,
})

// ada is me, kid 10, with the password's keys
const { body, dmKey } = await c.credentials('pw')
const ada = { kid: '10', ...body.key }
const adaSecret = { kid: '10', ...c.unlock(body.key.locked, dmKey)! }

beforeEach(() => {
  e2e.keys = []
  e2e.forged = false
  e2e.pins = {}
  e2e.pinsReady = 'yes'
  e2e.pinsFresh = false
  e2e.missing = []
  app.me = { id: '1', key: { kid: ada.kid, box: ada.box, sign: ada.sign } }
  server.answers = { 'POST /me/keys': { keys: [ada] }, 'GET /me/pins': { pins: null } }
})

it('takes my keys only with the public keys the server lists', async () => {
  await rememberKeys('1', body.auth_key, dmKey)
  expect(myKey()?.kid).toBe('10')
  expect(tampered()).toBe(false)
  expect(await myCode()).toEqual(c.restoreCode(ada))

  // a row the server made: my sealed keys under its own public key
  const evil = c.publicOf(keyPair('11'))

  server.answers['POST /me/keys'] = { keys: [ada, { ...evil, locked: ada.locked }] }
  await rememberKeys('1', body.auth_key, dmKey)
  app.me!.key = evil
  expect(e2e.keys.map((k) => k.kid)).toEqual(['10'])
  expect(e2e.forged).toBe(true)
  expect(myKey()).toBeUndefined()
  // the code comes from this device's key, so there is none to read out
  expect(await myCode()).toBeNull()

  // the newest kid with my public key but someone else's box
  e2e.forged = false
  app.me!.key = { ...ada, box: evil.box }
  expect(myKey()).toBeUndefined()
  expect(tampered()).toBe(true)
})

// bob's messages to ada, signed with one of his kids
const bob = {
  5: keyPair('5'),
  6: keyPair('6'),
  7: keyPair('7'),
  3: keyPair('3'),
  x: keyPair('x'),
}
let next = 100

function fromBob(
  kid: keyof typeof bob | ReturnType<typeof keyPair>,
  at: unknown = Date.now(),
  id = String(next++),
  extra: object = {},
): Message {
  const where = { channel_id: '9', parent_id: null, client_id: 'c' + id, sender_id: '2' }
  const e = c.seal({ body: 'hi', at, ...extra }, where, typeof kid === 'object' ? kid : bob[kid], [
    { user_id: '1', kid: ada.kid, box: ada.box },
  ])

  return {
    id,
    ...where,
    user_id: '2',
    body: '',
    e2e: e,
    locked: false,
    edited_at: null,
    created_at: new Date().toISOString(),
  } as unknown as Message
}

async function read(m: Message) {
  await vi.waitFor(() => expect(plainOf(m)).not.toBe('pending'))

  return plainOf(m)
}

it('checks old kids against the pin, not the server', async () => {
  e2e.keys = [{ ...adaSecret, pub: { box: ada.box, sign: ada.sign } }]
  const pub = (k: keyof typeof bob) => c.publicOf(bob[k])

  // pinned at kid 5; the server shows 7 now and lists a 3 it made up
  e2e.pins = { '2': { ...pub(5), verified: true, signs: { 5: pub(5).sign } } }
  app.users = { '2': { key: pub(7) } }
  server.answers['GET /users/2/keys'] = { keys: [pub(3), pub(5), pub(6), pub(7)] }

  expect(await read(fromBob(5))).toMatchObject({ body: 'hi' })
  expect(await read(fromBob(6))).toMatchObject({ body: 'hi' }) // between the pin and now
  expect(await read(fromBob(7))).toMatchObject({ body: 'hi' })
  expect(await read(fromBob(3))).toBe('failed')
})

it('turns away a kid that is not a number, and a plain text it cannot draw', async () => {
  e2e.keys = [{ ...adaSecret, pub: { box: ada.box, sign: ada.sign } }]
  const pub = (k: keyof typeof bob) => c.publicOf(bob[k])

  e2e.pins = { '2': { ...pub(5), verified: true, signs: { 5: pub(5).sign } } }
  app.users = { '2': { key: pub(7) } }
  // "x" compares as NaN: it must not pass the window between pin and now
  server.answers['GET /users/2/keys'] = { keys: [pub(5), pub('x'), pub(7)] }
  expect(await read(fromBob('x'))).toBe('failed')

  expect(await read(fromBob(5, 1e20))).toBe('failed')
  const file = { id: '1', name: 'a', mime: 'text/plain', size: 1, key: 'AA==', header: 'AA==' }

  expect(await read(fromBob(5, Date.now(), undefined, { files: [file, file] }))).toBe('failed')
  expect(await read(fromBob(5, Date.now(), undefined, { files: [{ ...file, id: '../me' }] }))).toBe(
    'failed',
  )

  for (const size of [-1, 1e300, NaN, '1'])
    expect(await read(fromBob(5, Date.now(), undefined, { files: [{ ...file, size }] }))).toBe(
      'failed',
    )

  expect(await read(fromBob(5, Date.now(), undefined, { files: [file] }))).toMatchObject({
    files: [file],
  })
})

it('marks a message shown at another time, and a copy shown twice', async () => {
  e2e.keys = [{ ...adaSecret, pub: { box: ada.box, sign: ada.sign } }]
  e2e.pins = { '2': { ...c.publicOf(bob[5]), verified: false } }
  app.users = { '2': { key: c.publicOf(bob[5]) } }

  expect(await read(fromBob(5))).not.toHaveProperty('late')
  expect(await read(fromBob(5, Date.now() - 3 * 86400_000))).toMatchObject({ late: true })

  const first = fromBob(5, Date.now(), '500')
  const copy = { ...first, id: '501' }

  expect(await read(first)).toMatchObject({ body: 'hi' })
  // which one is the copy only the server knows: neither opens
  expect(await read(copy)).toBe('failed')
  expect(plainOf(first)).toBe('failed')
})

it('notes a dm whose messages were sealed to a key this device lost', async () => {
  e2e.keys = [{ ...adaSecret, pub: { box: ada.box, sign: ada.sign } }]
  const m = fromBob(5)

  ;(m.e2e as Envelope).keys[0].kid = '4'
  expect(await read(m)).toBe('failed')
  expect(e2e.missing).toEqual(['9'])
})

it('seals to my key from this device and to no deactivated member', async () => {
  e2e.keys = [{ ...adaSecret, pub: { box: ada.box, sign: ada.sign } }]
  const bob = c.publicOf(keyPair('20'))
  const carol = c.publicOf(keyPair('30'))

  app.users = {
    '1': { key: { ...ada, box: carol.box } }, // the server's word for mine does not count
    '2': { key: bob },
    '3': { key: carol, deactivated: true } as { key: PublicKey },
  }
  const ch = { id: '9', kind: 'dm', member_ids: ['1', '2', '3'] } as unknown as Parameters<
    typeof seal
  >[0]
  const where = { channel_id: '9', parent_id: null, client_id: 'x', sender_id: '1' }
  const e = await seal(ch, where, { body: 'hi' })

  expect(e.keys.map((k) => k.user_id)).toEqual(['1', '2'])
  expect(c.open(e, where, ada.sign, [adaSecret], '1')).toMatchObject({ body: 'hi' })
})

const held = () => [{ ...adaSecret, pub: { box: ada.box, sign: ada.sign } }]
const pub = (k: keyof typeof bob) => c.publicOf(bob[k])

type Ch = Parameters<typeof blocked>[0]

it('keeps the members of a dm as first seen', async () => {
  e2e.keys = held()
  const carol = keyPair('30')

  e2e.pins = {
    '2': { ...pub(5), verified: false },
    '3': { ...c.publicOf(carol), verified: false },
  }
  app.users = { '2': { key: pub(5) }, '3': { key: c.publicOf(carol) } }
  const ch = { id: '19', kind: 'dm', member_ids: ['1', '2'] }

  app.channels['19'] = ch
  pinNew(ch as Ch)
  expect(blocked(ch as Ch)).toBe('')

  // the server adds carol: nothing goes out, and her messages do not open
  ch.member_ids = ['1', '2', '3']
  expect(blocked(ch as Ch)).toMatch(/other people/)
  const where = { channel_id: '19', parent_id: null, client_id: 'carol', sender_id: '3' }
  const e = c.seal({ body: 'hi', at: Date.now() }, where, carol, [
    { user_id: '1', kid: ada.kid, box: ada.box },
  ])
  const m = { ...fromBob(5), ...where, id: '900', user_id: '3', e2e: e } as Message

  expect(await read(m)).toBe('failed')
})

it('keeps a dm encrypted whatever kind the server calls it later', () => {
  expect(wasEncrypted({ id: '29', kind: 'dm', encrypted: true } as Ch)).toBe(true)
  expect(wasEncrypted({ id: '29', kind: 'private', encrypted: false } as Ch)).toBe(true)
  expect(wasEncrypted({ id: '30', kind: 'private', encrypted: false } as Ch)).toBe(false)
})

it('opens a message again when anything shown with it changes', async () => {
  e2e.keys = held()
  e2e.pins = { '2': { ...pub(5), verified: false } }
  app.users = { '2': { key: pub(5) } }
  const m = fromBob(5)

  expect(await read(m)).toMatchObject({ body: 'hi' })
  expect(await read({ ...m, user_id: '3' })).toBe('failed')
  expect(await read({ ...m, channel_id: '8' })).toBe('failed')
})

it('does not trust keys the server lists between, when a code is checked', async () => {
  e2e.keys = held()
  e2e.pins = { '2': { ...pub(5), verified: true, signs: { 5: pub(5).sign } } }
  app.users = { '2': { key: pub(7) } }
  // 6 is the server's own, between the checked pin and bob's real new key
  server.answers['GET /users/2/keys'] = { keys: [pub(5), pub(6), pub(7)] }
  expect(await read(fromBob(6))).toMatchObject({ body: 'hi', unchecked: true })

  await trust('2', true, pub(7))
  expect(Object.keys(e2e.pins['2'].signs!)).toEqual(['5', '7'])
  expect(await read(fromBob(6))).toBe('failed')
  expect(await read(fromBob(7))).not.toHaveProperty('unchecked')
})

it('joins pins only when they hold the same keys', () => {
  const real = { ...pub(5), verified: true, signs: { 5: pub(5).sign } }
  const forged = { ...pub(6), kid: '5', verified: false, signs: { 5: pub(6).sign } }

  expect(mergePins({ '2': real }, { '2': forged })['2']).toEqual(real)
  expect(mergePins({ '2': forged }, { '2': real })['2']).toEqual(real)
  // neither checked: neither counts as checked
  const both = mergePins({ '2': { ...real, verified: false } }, { '2': forged })['2']

  expect(both.verified).toBe(false)
  // same key, two sign keys for an old kid: that kid is dropped
  const a = { ...real, signs: { 3: pub(3).sign, 5: pub(5).sign } }
  const b = { ...real, signs: { 3: pub(6).sign, 5: pub(5).sign } }

  expect(mergePins({ '2': a }, { '2': b })['2'].signs).toEqual({ 5: pub(5).sign })
})

it('pins nobody new until the pins load, and brings the dms seen with them', async () => {
  e2e.keys = held()
  app.users = { '2': { key: pub(5) } }
  server.answers['GET /me/pins'] = new Error('down')
  await expect(loadPins()).rejects.toThrow()
  expect(e2e.pinsReady).toBe('failed')
  expect(await read(fromBob(5))).toBe('failed')
  expect(e2e.pins['2']).toBeUndefined()

  // a blob from before v2 is the pins alone
  server.answers['GET /me/pins'] = {
    pins: c.sealPins({ '2': { ...pub(5), verified: true } }, adaSecret),
  }
  await loadPins()
  expect(e2e.pinsReady).toBe('yes')
  expect(e2e.pins['2'].verified).toBe(true)

  // a new device learns the dms another one saw encrypted
  const synced = { v: 2, pins: {}, seen: { members: { '41': ['1', '2'] }, sealed: ['41'] } }

  server.answers['GET /me/pins'] = { pins: c.sealPins(synced, adaSecret) }
  await loadPins()
  expect(wasEncrypted({ id: '41', kind: 'private' } as Ch)).toBe(true)
  expect(blocked({ id: '41', kind: 'dm', member_ids: ['1', '3'] } as Ch)).toMatch(/other people/)
})

it('takes the members my other devices saw over a first sight before the pins came', async () => {
  e2e.keys = held()
  e2e.pinsReady = 'no'
  // the server shows this device a third member before the pins load
  const ch = { id: '51', kind: 'dm', member_ids: ['1', '2', '3'] }

  app.channels['51'] = ch
  pinNew(ch as Ch)
  const synced = { v: 2, pins: {}, seen: { members: { '51': ['1', '2'] }, sealed: ['51'] } }

  server.answers['GET /me/pins'] = { pins: '10.' + c.sealPins(synced, adaSecret) }
  await loadPins()
  expect(blocked(ch as Ch)).toMatch(/other people/)
})

it('stops on pins sealed to my key that do not open, and asks again without any', async () => {
  e2e.keys = held()
  server.answers['GET /me/pins'] = { pins: '10.' + c.sealPins({}, keyPair('10')) }
  await expect(loadPins()).rejects.toThrow()
  expect(e2e.pinsReady).toBe('failed')

  // none at all, or sealed to a key a reset lost: what a server that dropped them shows
  for (const pins of [null, '4.' + c.sealPins({}, keyPair('4'))]) {
    e2e.pins = {}
    server.answers['GET /me/pins'] = { pins }
    await loadPins()
    expect(e2e.pinsFresh).toBe(true)
  }

  app.users = { '2': { key: pub(5) } }
  server.answers['GET /users/2/keys'] = { keys: [pub(5)] }
  expect(await read(fromBob(5))).toMatchObject({ body: 'hi' })
  expect(e2e.pins['2'].fresh).toBe(true)
  const ch = { id: '9', kind: 'dm', member_ids: ['1', '2'] } as Ch

  isSecure = true

  try {
    expect(unconfirmed(ch)).toEqual(['2'])
    await trust('2', false)
    expect(unconfirmed(ch)).toEqual([])
  } finally {
    isSecure = false
    mem = null
  }
})

it('stays fresh after a reload when the pins it saved are still empty', async () => {
  e2e.keys = held()
  const seen = { members: { '61': ['1', '2'] }, sealed: ['61'] }
  const blob = (fresh?: true) => '10.' + c.sealPins({ v: 2, pins: {}, seen, fresh }, adaSecret)

  server.answers['GET /me/pins'] = { pins: blob(true) }
  await loadPins()
  expect(e2e.pinsFresh).toBe(true)

  // what it puts back keeps the mark
  app.users = { '2': { key: pub(5) } }
  server.answers['GET /users/2/keys'] = { keys: [pub(5)] }
  server.sent = {}
  await trust('2', false)
  const put = server.sent['PUT /me/pins'] as { pins: string }

  expect(c.openPins(put.pins.split('.')[1], adaSecret)).toMatchObject({ fresh: true })

  // an empty blob without the mark is a device that pinned nobody on purpose
  e2e.pins = {}
  server.answers['GET /me/pins'] = { pins: blob() }
  await loadPins()
  expect(e2e.pinsFresh).toBe(false)
})

it('remembers the newest text of a message after a reload', async () => {
  mem = new Map()

  try {
    e2e.keys = held()
    e2e.pins = { '2': { ...pub(5), verified: false } }
    app.users = { '2': { key: pub(5) } }
    const edited = fromBob(5, Date.now(), '700')

    expect(await read(edited)).not.toHaveProperty('late')
    await new Promise((r) => setTimeout(r, 1100))
    await loadKeys('1')
    // the text before the edit, shown again after the reload
    const old = fromBob(5, Date.now() - 60_000, '700')

    expect(await read(old)).toMatchObject({ late: true })
  } finally {
    isSecure = false
    mem = null
  }
})

// a client that stops in the second the save waits, like a switch to another account,
// keeps the newest texts: the rollback check needs them after the next start
it('stop saves the newest texts that wait', async () => {
  mem = new Map()

  try {
    e2e.keys = held()
    e2e.pins = { '2': { ...pub(5), verified: false } }
    app.users = { '2': { key: pub(5) } }
    await read(fromBob(5, Date.now(), '710'))
    x.stop()
    await new Promise((r) => setTimeout(r, 0))
    expect(mem.has('budgie.newest.1')).toBe(true)
  } finally {
    mem = null
  }
})

it('stops a dm my devices first saw with other members, for good', async () => {
  e2e.keys = held()
  const synced = (members: string[]) => ({
    pins:
      '10.' +
      c.sealPins({ v: 2, pins: {}, seen: { members: { '61': members }, sealed: [] } }, adaSecret),
  })

  // one device saw the server's list with a third member, the other the real one
  server.answers['GET /me/pins'] = synced(['1', '2', '3'])
  await loadPins()
  server.answers['GET /me/pins'] = synced(['1', '2'])
  await loadPins()

  // not even the list both lists hold, nor their union
  for (const member_ids of [
    ['1', '2'],
    ['1', '2', '3'],
  ])
    expect(blocked({ id: '61', kind: 'dm', member_ids } as Ch)).toMatch(/different people/)

  // two lists with nobody in common: nobody's messages open, and no new sight fills it
  server.answers['GET /me/pins'] = synced(['3'])
  await loadPins()
  app.channels['61'] = { id: '61', kind: 'dm', member_ids: ['1', '2'] }
  pinNew(app.channels['61'] as Ch)
  e2e.pins = { '2': { ...pub(5), verified: false } }
  app.users = { '2': { key: pub(5) } }
  const where = { channel_id: '61', parent_id: null, client_id: 'c61', sender_id: '2' }
  const e = c.seal({ body: 'hi', at: Date.now() }, where, bob[5], [
    { user_id: '1', kid: ada.kid, box: ada.box },
  ])

  expect(await read({ ...fromBob(5), ...where, id: '950', e2e: e } as Message)).toBe('failed')
})

it('writes encrypted only to keys pinned and accepted', () => {
  isSecure = true

  try {
    e2e.keys = held()
    const ch = { id: '9', kind: 'dm', member_ids: ['1', '2'] } as Ch

    app.users = { '2': { key: pub(5), display_name: 'Bob' } as { key: PublicKey } }
    // the server holds the key history back: no pin yet, nothing goes out
    expect(blocked(ch)).toMatch(/Checking the key/)
    // a fresh pin whose key the server then swaps
    e2e.pins = { '2': { ...pub(5), verified: false, fresh: true } }
    app.users['2'].key = pub(6)
    expect(blocked(ch)).toMatch(/Accept the key/)
    e2e.pins = { '2': { ...pub(6), verified: false } }
    expect(blocked(ch)).toBe('')
  } finally {
    isSecure = false
    mem = null
  }
})

it('over http an encrypted dm sends nothing, and stops what the server cannot explain', () => {
  e2e.keys = held()
  const ch = { id: '71', kind: 'dm', encrypted: true, member_ids: ['1', '2'] } as Ch

  app.users = { '2': { key: pub(5) } }
  expect(wasEncrypted(ch)).toBe(true)

  // the server takes no plain text here, whatever the pins say
  for (const ready of ['no', 'failed', 'yes'] as const) {
    e2e.pinsReady = ready
    expect(blocked(ch)).toMatch(/only over https/)
  }

  e2e.pins = { '2': { ...pub(5), verified: false, fresh: true } }
  expect(unconfirmed(ch)).toEqual([])
  // an encrypted dm shown as a channel
  expect(blocked({ id: '71', kind: 'private' } as Ch)).toMatch(/as a channel/)
})

it('encrypts a dm with no license at all, over https with keys', () => {
  e2e.keys = held()
  app.me = { ...app.me, license: null }
  const ch = { id: '9', kind: 'dm', member_ids: ['1', '2'] } as Ch

  expect(x.active()).toBe(false)
  expect(x.encrypts(ch)).toBe(false)
  isSecure = true

  try {
    expect(x.active()).toBe(true)
    expect(x.encrypts(ch)).toBe(true)
    expect(x.encrypts({ id: '8', kind: 'public' } as Ch)).toBe(false)
  } finally {
    isSecure = false
  }
})

it('marks an older text under another id, or opened before', async () => {
  e2e.keys = held()
  e2e.pins = { '2': { ...pub(5), verified: false } }
  app.users = { '2': { key: pub(5) } }
  const old = fromBob(5, Date.now() - 60_000, '810')
  const edited = { ...fromBob(5, Date.now(), '810'), edited_at: new Date().toISOString() }

  expect(await read(old)).not.toHaveProperty('late')
  expect(await read(edited)).not.toHaveProperty('late')
  // the old text again, from what was opened before
  expect(plainOf(old)).toMatchObject({ late: true })
  // and under an id the server made up: never shown as the newest
  const moved = await read({ ...old, id: '811' })

  expect(moved === 'failed' || (typeof moved === 'object' && moved.late)).toBe(true)
})

it('never pins my own identity from the server, and marks what it vouches for', async () => {
  e2e.keys = held()
  e2e.pins = {}
  app.users = { '1': { key: { kid: ada.kid, box: ada.box, sign: ada.sign } } }
  // a message "from me", signed with a key the server made up and lists as an old one of mine
  const fake = keyPair('3')

  server.answers['GET /users/1/keys'] = { keys: [c.publicOf(fake), ada] }
  const where = { channel_id: '81', parent_id: null, client_id: 'mine', sender_id: '1' }
  const e = c.seal({ body: 'hi', at: Date.now() }, where, fake, [
    { user_id: '1', kid: ada.kid, box: ada.box },
  ])
  const m = { ...fromBob(5), ...where, id: '960', user_id: '1', e2e: e } as Message

  expect(await read(m)).toMatchObject({ body: 'hi', unchecked: true })
  expect(e2e.pins['1']).toBeUndefined()

  // a kid the server does not even list does not open
  server.answers['GET /users/1/keys'] = { keys: [ada] }
  const gone = { ...m, id: '961', client_id: 'mine2' }
  const e2 = c.seal(
    { body: 'hi', at: Date.now() },
    { ...where, client_id: 'mine2' },
    keyPair('2'),
    [{ user_id: '1', kid: ada.kid, box: ada.box }],
  )

  expect(await read({ ...gone, e2e: e2 })).toBe('failed')

  // what I wrote with a key I hold is not marked
  const own = c.seal({ body: 'hi', at: Date.now() }, { ...where, client_id: 'mine3' }, adaSecret, [
    { user_id: '1', kid: ada.kid, box: ada.box },
  ])

  expect(await read({ ...m, id: '962', client_id: 'mine3', e2e: own })).not.toHaveProperty(
    'unchecked',
  )
})

// historyOf keeps a list per newest kid: a kid of its own here gets this test's list
const myKeyAs = (kid: string) => ({ kid, box: ada.box, sign: ada.sign })

it('takes a key of mine from the server only when older than what I hold', async () => {
  e2e.keys = held()
  e2e.pins = {}
  app.users = { '1': { key: myKeyAs('1001') } }
  const fake = keyPair('11')

  server.answers['GET /users/1/keys'] = { keys: [ada, c.publicOf(fake)] }
  const where = { channel_id: '82', parent_id: null, client_id: 'newer', sender_id: '1' }
  const e = c.seal({ body: 'hi', at: Date.now() }, where, fake, [
    { user_id: '1', kid: ada.kid, box: ada.box },
  ])
  const m = { ...fromBob(5), ...where, id: '970', user_id: '1', e2e: e } as Message

  expect(await read(m)).toBe('failed')
})

it('gives no key back for a message of mine only the server vouches for', async () => {
  e2e.keys = held()
  const bobKey = pub(5)

  app.users = {
    '1': { key: myKeyAs('1002') },
    '2': { key: bobKey },
  }
  app.channels['83'] = { id: '83', kind: 'dm', member_ids: ['1', '2'] }
  e2e.pins = { '2': { ...bobKey, verified: false } }
  const fake = keyPair('3')

  server.answers['GET /users/1/keys'] = { keys: [c.publicOf(fake), ada] }
  const where = { channel_id: '83', parent_id: null, client_id: 'give', sender_id: '1' }
  const e = c.seal({ body: 'hi', at: Date.now() }, where, fake, [
    { user_id: '1', kid: ada.kid, box: ada.box },
  ])
  const forged = { ...fromBob(5), ...where, id: '971', user_id: '1', e2e: e } as Message

  server.answers['GET /dms/83/missing-keys'] = { messages: [forged], has_more: false }
  server.sent = {}
  const given = await x.giveBack(
    { channel_id: '83', user_id: '2', kid: bobKey.kid },
    c.restoreCode(bobKey).join(''),
    () => {},
  )

  expect(given).toBe(true)
  expect(server.sent).not.toHaveProperty('POST /dms/83/message-keys')
})

// giveBack only returns what the sender once sealed to the requester
function dmWithBob(id: string) {
  e2e.keys = held()
  const bobKey = pub(5)

  app.users = { '1': { key: myKeyAs('1003') }, '2': { key: bobKey } }
  app.channels[id] = { id, kind: 'dm', member_ids: ['1', '2'] }
  e2e.pins = { '2': { ...bobKey, verified: false, signs: { 5: bobKey.sign } } }
  server.answers['GET /users/2/keys'] = { keys: [bobKey] }
  server.answers['POST /dms/' + id + '/message-keys'] = { added: 1 }

  const msg = (mid: string, to: { user_id: string; kid: string; box: string }[]): Message => {
    const where = { channel_id: id, parent_id: null, client_id: 'q' + mid, sender_id: '2' }

    return {
      ...fromBob(5),
      ...where,
      id: mid,
      user_id: '2',
      e2e: c.seal({ body: 'hi', at: Date.now() }, where, bob[5], to),
    } as Message
  }

  return { bobKey, msg }
}

it('gives back a key only for a message the requester once had a copy of', async () => {
  mem = new Map()

  try {
    const { bobKey, msg } = dmWithBob('84')
    const meTo = { user_id: '1', kid: ada.kid, box: ada.box }
    const withCopy = msg('980', [meTo, { user_id: '2', kid: bobKey.kid, box: bobKey.box }])
    const noCopy = msg('981', [meTo]) // sent while bob was deactivated: no copy for him

    server.answers['GET /dms/84/missing-keys'] = { messages: [withCopy, noCopy], has_more: false }
    server.sent = {}
    const ok = await x.giveBack(
      { channel_id: '84', user_id: '2', kid: bobKey.kid },
      c.restoreCode(bobKey).join(''),
      () => {},
    )
    const sent = server.sent['POST /dms/84/message-keys'] as { keys: { message_id: string }[] }

    expect(ok).toBe(true)
    expect(sent.keys.map((k) => k.message_id)).toEqual(['980'])
  } finally {
    mem = null
  }
})

it('posts nothing when no message has the requester in its keys', async () => {
  mem = new Map()

  try {
    const { bobKey, msg } = dmWithBob('85')
    const meTo = { user_id: '1', kid: ada.kid, box: ada.box }
    // a copy for someone else only: user 3 in the keys must not count for user 2
    const other = msg('982', [meTo, { user_id: '3', kid: bobKey.kid, box: bobKey.box }])

    server.answers['GET /dms/85/missing-keys'] = { messages: [other], has_more: false }
    server.sent = {}
    const ok = await x.giveBack(
      { channel_id: '85', user_id: '2', kid: bobKey.kid },
      c.restoreCode(bobKey).join(''),
      () => {},
    )

    expect(ok).toBe(true)
    expect(server.sent).not.toHaveProperty('POST /dms/85/message-keys')
  } finally {
    mem = null
  }
})

// the vouching check still holds when the forged message does have a copy for the requester
it('gives no key back for a forged message of mine even with a copy for the requester', async () => {
  mem = new Map()

  try {
    e2e.keys = held()
    const bobKey = pub(5)

    app.users = { '1': { key: myKeyAs('1004') }, '2': { key: bobKey } }
    app.channels['86'] = { id: '86', kind: 'dm', member_ids: ['1', '2'] }
    e2e.pins = { '2': { ...bobKey, verified: false } }
    const fake = keyPair('3') // a key of mine that I do not hold

    server.answers['GET /users/1/keys'] = { keys: [c.publicOf(fake), ada] }
    const where = { channel_id: '86', parent_id: null, client_id: 'forge', sender_id: '1' }
    const e = c.seal({ body: 'hi', at: Date.now() }, where, fake, [
      { user_id: '1', kid: ada.kid, box: ada.box },
      { user_id: '2', kid: bobKey.kid, box: bobKey.box },
    ])
    const forged = { ...fromBob(5), ...where, id: '990', user_id: '1', e2e: e } as Message

    server.answers['GET /dms/86/missing-keys'] = { messages: [forged], has_more: false }
    server.sent = {}
    const given = await x.giveBack(
      { channel_id: '86', user_id: '2', kid: bobKey.kid },
      c.restoreCode(bobKey).join(''),
      () => {},
    )

    expect(given).toBe(true)
    expect(server.sent).not.toHaveProperty('POST /dms/86/message-keys')
  } finally {
    mem = null
  }
})

// h6: secret keys reach storage only in a secure context, under the names the web always used
for (const secure of [false, true]) {
  it(`rememberKeys, secure ${secure}: secret keys in storage = ${secure}`, async () => {
    mem = new Map()
    isSecure = secure

    try {
      await rememberKeys('1', body.auth_key, dmKey)
      // memory always has them, so the session works either way
      expect(e2e.keys.map((k) => k.kid)).toEqual(['10'])
      expect([...mem.keys()].filter((k) => k.startsWith('budgie.keys.'))).toEqual(
        secure ? ['budgie.keys.1'] : [],
      )

      if (secure) expect(JSON.parse(mem.get('budgie.keys.1')!)[0].kid).toBe('10')
      else expect(JSON.stringify([...mem])).not.toContain(c.toStored(adaSecret).box)
    } finally {
      mem = null
      isSecure = false
    }
  })
}

// a web user's keys from before core, under the same names, still open
it('loads keys a web client stored as budgie.keys.<id>', async () => {
  mem = new Map([['budgie.keys.1', JSON.stringify([c.toStored(adaSecret)])]])

  try {
    e2e.keys = []
    await loadKeys('1')
    expect(e2e.keys.map((k) => k.kid)).toEqual(['10'])
  } finally {
    mem = null
  }
})

// n38: a request that did not get through is asked again at the next login
it('keeps the lost mark while asking for the old messages fails', async () => {
  mem = new Map([['budgie.lost.1', 'true']])

  try {
    e2e.keys = held()
    app.channels = { '9': { id: '9', kind: 'dm', encrypted: true, member_ids: ['1', '2'] } }
    server.answers['POST /dms/9/key-requests'] = new TypeError('network down')
    await x.requestLost()
    expect(mem.get('budgie.lost.1')).toBe('true')

    delete server.answers['POST /dms/9/key-requests']
    await x.requestLost()
    expect(mem.has('budgie.lost.1')).toBe(false)
  } finally {
    mem = null
    app.channels = {}
  }
})

// n40: an edit from my other device, whose clock is behind, is not an old text
it('seals an edit after the text it replaces, whatever the clock says', async () => {
  e2e.keys = held()
  const ch = { id: '9', kind: 'dm', member_ids: ['1', '2'] } as Ch
  const where = { channel_id: '9', parent_id: null, client_id: 'mine-n40', sender_id: '1' }
  const mine = (e: Envelope, edited_at: string | null) =>
    ({
      ...fromBob(5),
      ...where,
      id: '940',
      user_id: '1',
      e2e: e,
      edited_at,
    }) as Message

  expect(await read(mine(await seal(ch, where, { body: 'a' }), null))).not.toHaveProperty('late')
  const now = Date.now()
  const clock = vi.spyOn(Date, 'now').mockReturnValue(now - 10 * 60_000)

  try {
    const edit = await seal(ch, where, { body: 'b' })

    clock.mockRestore()
    expect(await read(mine(edit, new Date(now).toISOString()))).not.toHaveProperty('late')
  } finally {
    clock.mockRestore()
  }
})

// n41: logout leaves nothing of the keys in memory, and nothing comes back to storage
it('stop at a logout drops the keys, the opened texts and the save that waits', async () => {
  mem = new Map()

  try {
    e2e.keys = held()
    e2e.pins = { '2': { ...pub(5), verified: false } }
    app.users = { '2': { key: pub(5) } }
    expect(await read(fromBob(5))).toMatchObject({ body: 'hi' })
    x.stop(false)
    await new Promise((r) => setTimeout(r, 1100))
    expect(mem.has('budgie.newest.1')).toBe(false)
    expect(e2e.keys).toEqual([])
    expect((x as unknown as { openedMap: Map<string, unknown> }).openedMap.size).toBe(0)
  } finally {
    mem = null
  }
})

it('keeps the opened texts to a cap, the least read first out', async () => {
  e2e.keys = held()
  e2e.pins = { '2': { ...pub(5), verified: false } }
  app.users = { '2': { key: pub(5) } }
  const map = (x as unknown as { openedMap: Map<string, unknown> }).openedMap

  map.clear()

  for (let i = 0; i < 2000; i++) map.set('fake' + i, { body: '' })

  const m = fromBob(5)

  expect(await read(m)).toMatchObject({ body: 'hi' })
  expect(map.size).toBe(2000)
  expect(map.has('fake0')).toBe(false)
  expect(plainOf(m)).toMatchObject({ body: 'hi' })
  map.clear()
})

// kids are 63-bit ids as strings. 2^53 and 2^53 + 1 are one number to Number().
const S2 = '9007199254740992'
const S3 = '9007199254740993'
const S4 = '9007199254740994'
const LO = '999999999999999998'
const P18 = '999999999999999999'
const A19 = '1000000000000000000'
const B19 = '1000000000000000001'
const C19 = '1000000000000000002'
const big = Object.fromEntries(
  [S2, S3, S4, LO, P18, A19, B19, C19].map((k) => [k, keyPair(k)]),
) as Record<string, ReturnType<typeof keyPair>>
const bigPub = (k: string) => c.publicOf(big[k])
const pinAt = (k: string, signs: string[] = [k]) => ({
  ...bigPub(k),
  verified: false,
  signs: Object.fromEntries(signs.map((s) => [s, bigPub(s).sign])),
})
const BAD_KIDS: unknown[] = ['007', '1e3', '', '12a', '10000000000000000000', 1000]

it('opens a kid between the pin and now by string order, past 2^53 and at 19 digits', async () => {
  e2e.keys = held()

  e2e.pins = { '2': pinAt(S2) }
  app.users = { '2': { key: bigPub(S4) } }
  server.answers['GET /users/2/keys'] = { keys: [bigPub(S2), bigPub(S3), bigPub(S4)] }
  expect(await read(fromBob(big[S3]))).toMatchObject({ body: 'hi' })

  // pin at 18 digits, now at 19
  e2e.pins = { '2': pinAt(P18) }
  app.users = { '2': { key: bigPub(B19) } }
  server.answers['GET /users/2/keys'] = { keys: [LO, P18, A19, B19, C19].map(bigPub) }
  expect(await read(fromBob(big[A19]))).toMatchObject({ body: 'hi' })
  expect(await read(fromBob(big[B19]))).toMatchObject({ body: 'hi' })
  expect(await read(fromBob(big[LO]))).toBe('failed') // older than the pin
  expect(await read(fromBob(big[C19]))).toBe('failed') // newer than now
})

it('takes a lost key of mine only when its kid is older than what I hold, by string order', async () => {
  const mine = (kid: string) => ({ ...adaSecret, kid, pub: { box: ada.box, sign: ada.sign } })
  const fromMe = async (signer: ReturnType<typeof keyPair>, heldKid: string, id: string) => {
    const where = { channel_id: '87', parent_id: null, client_id: 'big' + id, sender_id: '1' }
    const e = c.seal({ body: 'hi', at: Date.now() }, where, signer, [
      { user_id: '1', kid: heldKid, box: ada.box },
    ])

    return read({ ...fromBob(5), ...where, id, user_id: '1', e2e: e } as Message)
  }

  e2e.pins = {}

  // held S3, lost S2: one number to Number()
  e2e.keys = [mine(S3)]
  app.users = { '1': { key: myKeyAs(S3) } }
  server.answers['GET /users/1/keys'] = { keys: [bigPub(S2), myKeyAs(S3)] }
  expect(await fromMe(big[S2], S3, '990')).toMatchObject({ body: 'hi', unchecked: true })

  // held at 19 digits, lost at 18 and 19
  e2e.keys = [mine(B19)]
  app.users = { '1': { key: myKeyAs(B19) } }
  server.answers['GET /users/1/keys'] = { keys: [bigPub(P18), bigPub(A19), bigPub(C19)] }
  expect(await fromMe(big[P18], B19, '991')).toMatchObject({ body: 'hi', unchecked: true })
  expect(await fromMe(big[A19], B19, '992')).toMatchObject({ body: 'hi', unchecked: true })
  expect(await fromMe(big[C19], B19, '993')).toBe('failed')
})

it('a first pin takes the older kids by string order', async () => {
  e2e.keys = held()

  e2e.pins = {}
  app.users = { '2': { key: bigPub(S3) } }
  server.answers['GET /users/2/keys'] = { keys: [bigPub(S2), bigPub(S3), bigPub(S4)] }
  expect(await read(fromBob(big[S2]))).toMatchObject({ body: 'hi' })
  expect(Object.keys(e2e.pins['2'].signs).sort()).toEqual([S2, S3])

  e2e.pins = {}
  app.users = { '2': { key: bigPub(B19) } }
  server.answers['GET /users/2/keys'] = { keys: [LO, P18, A19, B19, C19].map(bigPub) }
  expect(await read(fromBob(big[P18]))).toMatchObject({ body: 'hi' })
  expect(e2e.pins['2'].kid).toBe(B19)
  expect(Object.keys(e2e.pins['2'].signs).sort()).toEqual([LO, P18, A19, B19].sort())
})

it('trust takes the kids between the old pin and now by string order', async () => {
  e2e.keys = held()

  e2e.pins = { '2': pinAt(S2) }
  app.users = { '2': { key: bigPub(S4) } }
  server.answers['GET /users/2/keys'] = { keys: [bigPub(S2), bigPub(S3), bigPub(S4)] }
  await trust('2', false)
  expect(Object.keys(e2e.pins['2'].signs).sort()).toEqual([S2, S3, S4])

  e2e.pins = { '2': pinAt(P18) }
  app.users = { '2': { key: bigPub(C19) } }
  server.answers['GET /users/2/keys'] = { keys: [LO, P18, A19, B19, C19].map(bigPub) }
  await trust('2', false)
  expect(e2e.pins['2'].kid).toBe(C19)
  expect(Object.keys(e2e.pins['2'].signs).sort()).toEqual([P18, A19, B19, C19].sort())
})

it('mergePins keeps the newer kid by string order', () => {
  const pin = (kid: string) => ({ ...pub(5), kid, verified: false })

  for (const [old, now] of [
    [S2, S3],
    [P18, A19],
    [A19, B19],
    ['9223372036854775806', '9223372036854775807'],
  ]) {
    expect(mergePins({ '2': pin(old) }, { '2': pin(now) })['2'].kid).toBe(now)
    expect(mergePins({ '2': pin(now) }, { '2': pin(old) })['2'].kid).toBe(now)
  }
})

it('mergePins never lets a bad kid win, nor replaces one with a good kid', () => {
  const pin = (kid: unknown) => ({ ...pub(5), kid: kid as string, verified: false })

  for (const bad of BAD_KIDS) {
    expect(mergePins({ '2': pin(A19) }, { '2': pin(bad) })['2'].kid).toBe(A19)
    // nothing compares to a bad kid, so the pin there stays
    expect(mergePins({ '2': pin(bad) }, { '2': pin(A19) })['2'].kid).toBe(bad)
  }
})

it('keeps my keys in kid order by string order', async () => {
  const kids = [B19, A19, S3, S2, P18]
  const keys = kids.map((kid) => ({
    ...bigPub(kid),
    locked: c.lock({ box: big[kid].box, sign: big[kid].sign }, dmKey),
  }))

  server.answers['POST /me/keys'] = { keys }
  await rememberKeys('1', body.auth_key, dmKey)
  expect(e2e.keys.map((k) => k.kid)).toEqual([S2, S3, P18, A19, B19])
})

it('turns away a bad kid in the window between pin and now, and as the newest key', async () => {
  e2e.keys = held()

  for (const bad of BAD_KIDS) {
    const kp = keyPair(bad as string)

    // a window as wide as Number() would read any of them
    e2e.pins = { '2': { ...pub(5), verified: false, signs: { 5: pub(5).sign } } }
    app.users = { '2': { key: { ...pub(7), kid: '99999999999999999999' } } }
    server.answers['GET /users/2/keys'] = { keys: [pub(5), c.publicOf(kp)] }
    expect(await read(fromBob(kp))).toBe('failed')

    // the newest key with a bad kid: no first pin, and trust pins nothing
    e2e.pins = {}
    app.users = { '2': { key: c.publicOf(kp) } }
    expect(await read(fromBob(kp))).toBe('failed')
    expect(e2e.pins['2']).toBeUndefined()
    await trust('2', false)
    expect(e2e.pins['2']).toBeUndefined()
  }
})

// --- giving old messages back: nothing leaves on the server's word alone ---

it('gives nothing back on a wrong code, and everything on the right one', async () => {
  mem = new Map()

  try {
    const { bobKey, msg } = dmWithBob('87')
    const meTo = { user_id: '1', kid: ada.kid, box: ada.box }
    const toBob = { user_id: '2', kid: bobKey.kid, box: bobKey.box }
    const r = { channel_id: '87', user_id: '2', kid: bobKey.kid }
    const code = c.restoreCode(bobKey)
    const off = code.join('').replace(/.$/, (d) => String((Number(d) + 1) % 10))

    server.answers['GET /dms/87/missing-keys'] = {
      messages: [msg('983', [meTo, toBob])],
      has_more: false,
    }
    server.sent = {}

    // one digit off, nothing typed, and the code of another key
    for (const wrong of [off, '', c.restoreCode(ada).join('')]) {
      expect(await x.giveBack(r, wrong, () => {})).toBe(false)
    }

    // the server was not even asked for the messages, and bob's key is not checked
    expect(server.sent).not.toHaveProperty('GET /dms/87/missing-keys')
    expect(server.sent).not.toHaveProperty('POST /dms/87/message-keys')
    expect(e2e.pins['2'].verified).toBe(false)

    // as read out over the phone, in groups
    const steps: number[] = []

    expect(await x.giveBack(r, code.join(' '), (n) => steps.push(n))).toBe(true)
    const sent = server.sent['POST /dms/87/message-keys'] as {
      user_id: string
      kid: string
      keys: { message_id: string; enc: string }[]
    }

    expect(sent).toMatchObject({ user_id: '2', kid: bobKey.kid })
    expect(sent.keys.map((k) => k.message_id)).toEqual(['983'])
    expect(steps).toEqual([1])
    expect(e2e.pins['2'].verified).toBe(true)
  } finally {
    mem = null
  }
})

it('gives nothing back to someone the dm does not have, or for a kid they did not ask with', async () => {
  mem = new Map()

  try {
    const { bobKey, msg } = dmWithBob('88')
    const meTo = { user_id: '1', kid: ada.kid, box: ada.box }
    const toBob = { user_id: '2', kid: bobKey.kid, box: bobKey.box }
    const code = c.restoreCode(bobKey).join('')

    server.answers['GET /dms/88/missing-keys'] = {
      messages: [msg('984', [meTo, toBob])],
      has_more: false,
    }
    server.sent = {}

    // the request names an older kid than the key the code is of
    expect(await x.giveBack({ channel_id: '88', user_id: '2', kid: '4' }, code, () => {})).toBe(
      false,
    )

    // bob is not in this dm, whatever the request says
    app.channels['88'] = { id: '88', kind: 'dm', member_ids: ['1', '3'] }
    expect(
      await x.giveBack({ channel_id: '88', user_id: '2', kid: bobKey.kid }, code, () => {}),
    ).toBe(false)

    // a dm this client does not know
    expect(
      await x.giveBack({ channel_id: '8800', user_id: '2', kid: bobKey.kid }, code, () => {}),
    ).toBe(false)
    expect(server.sent).not.toHaveProperty('GET /dms/88/missing-keys')
    expect(server.sent).not.toHaveProperty('POST /dms/88/message-keys')
  } finally {
    mem = null
  }
})

it('gives no key back for a message of another dm the server slipped in', async () => {
  mem = new Map()

  try {
    const { bobKey, msg } = dmWithBob('89')
    const meTo = { user_id: '1', kid: ada.kid, box: ada.box }
    const toBob = { user_id: '2', kid: bobKey.kid, box: bobKey.box }
    // bob really wrote this, to ada and himself, but in dm 9
    const there = { channel_id: '9', parent_id: null, client_id: 'q985', sender_id: '2' }
    const other = {
      ...fromBob(5),
      ...there,
      id: '985',
      e2e: c.seal({ body: 'elsewhere', at: Date.now() }, there, bob[5], [meTo, toBob]),
    } as Message

    for (const listed of [other, { ...other, id: '986', channel_id: '89' }]) {
      server.answers['GET /dms/89/missing-keys'] = {
        messages: [listed, msg('987', [meTo, toBob])],
        has_more: false,
      }
      server.sent = {}
      await x.giveBack(
        { channel_id: '89', user_id: '2', kid: bobKey.kid },
        c.restoreCode(bobKey).join(''),
        () => {},
      )
      const sent = server.sent['POST /dms/89/message-keys'] as { keys: { message_id: string }[] }

      expect(sent.keys.map((k) => k.message_id)).toEqual(['987'])
    }
  } finally {
    mem = null
  }
})

// --- a key that changed after it was checked ---

it('stops writing when a checked key changes, and not for one only seen', () => {
  isSecure = true

  try {
    e2e.keys = held()
    const ch = { id: '90', kind: 'dm', member_ids: ['1', '2'] } as Ch
    const was = pub(5)

    app.users = { '2': { key: was, display_name: 'Bob' } as { key: PublicKey } }
    e2e.pins = { '2': { ...was, verified: true } }
    expect(blocked(ch)).toBe('')
    expect(x.isVerified(ch, '2')).toBe(true)

    // a new kid, or the same kid with another box or sign key
    for (const now of [pub(6), { ...was, box: pub(6).box }, { ...was, sign: pub(6).sign }]) {
      app.users['2'].key = now
      const why = blocked(ch)

      expect(why).toMatch(/security code of Bob changed/)
      expect(x.alarming(why)).toBe(true)
      expect(x.isVerified(ch, '2')).toBe(false)
      expect(x.changed(ch)).toEqual(['2'])
    }

    // a key never compared may change: the banner says so, writing goes on
    e2e.pins = { '2': { ...was, verified: false } }
    app.users['2'].key = pub(6)
    expect(blocked(ch)).toBe('')
    expect(x.changed(ch)).toEqual(['2'])
  } finally {
    isSecure = false
  }
})

it('pins nothing as checked when the key changed while the code was compared', async () => {
  e2e.keys = held()
  const shown = pub(5)

  e2e.pins = { '2': { ...shown, verified: false } }
  // the user looked at the code of key 5; the server lists 6 by the time they confirm
  app.users = { '2': { key: pub(6) } }
  server.answers['GET /users/2/keys'] = { keys: [shown, pub(6)] }

  await expect(trust('2', true, shown)).rejects.toThrow(/changed while you checked/)
  await expect(trust('2', true, { ...pub(6), box: shown.box })).rejects.toThrow(/changed/)
  expect(e2e.pins['2']).toMatchObject({ kid: '5', verified: false })

  // the key on screen is the key now: it is pinned as checked
  await trust('2', true, pub(6))
  expect(e2e.pins['2']).toMatchObject({ ...pub(6), verified: true })
})

// --- a key of mine the server changed ---

it('marks my keys forged when the server lists one I hold with other public keys', async () => {
  const old = keyPair('8')
  const oldPub = c.publicOf(old)
  const evil = c.publicOf(keyPair('8'))
  const holding = () => [{ ...old, pub: { box: oldPub.box, sign: oldPub.sign } }, ...held()]

  // after a reset the old key has no password on it; this device still holds it
  e2e.keys = holding()
  server.answers['POST /me/keys'] = { keys: [{ ...oldPub, locked: null }, ada] }
  server.sent = {}
  await rememberKeys('1', body.auth_key, dmKey)
  expect(e2e.forged).toBe(false)
  expect(tampered()).toBe(false)

  // and seals it with the new password, for my other devices
  const put = server.sent['PUT /me/keys/8'] as { auth_key: string; locked: string }

  expect(put.auth_key).toBe(body.auth_key)
  expect(c.unlock(put.locked, dmKey)).toEqual({ box: old.box, sign: old.sign })

  // the same kid with a box key, or a sign key, that is not mine
  for (const row of [
    { ...oldPub, box: evil.box },
    { ...oldPub, sign: evil.sign },
  ]) {
    e2e.keys = holding()
    e2e.forged = false
    server.answers['POST /me/keys'] = { keys: [{ ...row, locked: null }, ada] }
    server.sent = {}
    await rememberKeys('1', body.auth_key, dmKey)
    expect(e2e.forged).toBe(true)
    expect(tampered()).toBe(true)
    expect(server.sent).not.toHaveProperty('PUT /me/keys/8')
  }
})

it('marks my keys forged when the newest key has no password on it', async () => {
  // a row the server added after mine: nothing of mine could have made it
  server.answers['POST /me/keys'] = {
    keys: [ada, { ...c.publicOf(keyPair('11')), locked: null }],
  }
  await rememberKeys('1', body.auth_key, dmKey)
  expect(e2e.forged).toBe(true)
  expect(e2e.keys.map((k) => k.kid)).toEqual(['10'])
})

it('writes nothing to a dm while my keys are forged', () => {
  isSecure = true

  try {
    e2e.keys = held()
    const dm = { id: '91', kind: 'dm', member_ids: ['1', '2'] } as Ch

    app.users = { '2': { key: pub(5), display_name: 'Bob' } as { key: PublicKey } }
    e2e.pins = { '2': { ...pub(5), verified: false } }
    expect(blocked(dm)).toBe('')

    // my newest key is fine, an older row was not: still nothing goes out
    e2e.forged = true
    expect(myKey()?.kid).toBe('10')
    expect(tampered()).toBe(true)
    const why = blocked(dm)

    expect(why).toMatch(/lists a key as yours that this device did not make/)
    expect(x.alarming(why)).toBe(true)
    // a public channel has no keys in it
    expect(blocked({ id: '92', kind: 'public' } as Ch)).toBe('')
  } finally {
    isSecure = false
  }
})

// --- what a message may hold, and when it is shown ---

it('does not open a text longer than a message may be', async () => {
  e2e.keys = held()
  e2e.pins = { '2': { ...pub(5), verified: false } }
  app.users = { '2': { key: pub(5) } }
  app.me = { ...app.me, limits: { 'message.max_chars': 5 } }

  expect(await read(fromBob(5, Date.now(), undefined, { body: 'x'.repeat(6) }))).toBe('failed')
  expect(await read(fromBob(5, Date.now(), undefined, { body: 'x'.repeat(5) }))).toMatchObject({
    body: 'xxxxx',
  })
})

it('marks an older text shown again under a new edit time, and keeps the mark', async () => {
  e2e.keys = held()
  e2e.pins = { '2': { ...pub(5), verified: false } }
  app.users = { '2': { key: pub(5) } }
  const now = Date.now()
  const newer = { ...fromBob(5, now, '820'), edited_at: new Date(now).toISOString() }
  // sealed a minute before, so its time alone looks fine
  const older = {
    ...fromBob(5, now - 60_000, '820'),
    edited_at: new Date(now + 1000).toISOString(),
  }

  expect(await read(newer)).not.toHaveProperty('late')
  expect(await read(older)).toMatchObject({ late: true })
  // with no storage, like a private window, the keys loading again forget the newest times;
  // what was found late stays late
  await loadKeys('1')
  expect(plainOf(older)).toMatchObject({ late: true })
})

it('flags plain text in an encrypted dm', () => {
  const plain = { ...fromBob(5), id: '830', channel_id: '172', e2e: null, body: 'hi' } as Message

  expect(x.unverified(plain, { id: '172', kind: 'dm', encrypted: true } as Ch)).toBe(true)
  expect(x.unverified({ ...plain, channel_id: '173' }, { id: '173', kind: 'dm' } as Ch)).toBe(false)
})

it('over https writes nothing plain to a dm while this device has no key', () => {
  const ch = { id: '174', kind: 'dm', member_ids: ['1', '2'] } as Ch

  app.users = { '2': { key: pub(5) } }
  // over http a dm without keys takes plain text
  expect(blocked(ch)).toBe('')
  isSecure = true

  try {
    expect(blocked(ch)).toMatch(/Enter your password/)
  } finally {
    isSecure = false
  }
})

it('asks for the messages of a key lost with a reset, in each encrypted dm', async () => {
  mem = new Map()

  try {
    // kid 8 has no password on it and this device never held it
    server.answers['POST /me/keys'] = {
      keys: [{ ...c.publicOf(keyPair('8')), locked: null }, ada],
    }
    await rememberKeys('1', body.auth_key, dmKey)
    expect(e2e.forged).toBe(false)
    app.channels = {
      '175': { id: '175', kind: 'dm', encrypted: true, member_ids: ['1', '2'] },
      '176': { id: '176', kind: 'dm', encrypted: true, member_ids: ['1', '3'] },
      '177': { id: '177', kind: 'dm', encrypted: false, member_ids: ['1', '2'] },
    }
    server.sent = {}
    await x.requestLost()
    expect(Object.keys(server.sent).sort()).toEqual([
      'POST /dms/175/key-requests',
      'POST /dms/176/key-requests',
    ])
    expect(server.sent['POST /dms/175/key-requests']).toMatchObject({ kid: '10' })
  } finally {
    mem = null
    app.channels = {}
  }
})

it('a new password seals again only the keys that open to their listed public keys', async () => {
  const auth = new Auth((x as unknown as { api: Api }).api, x, async () => {})
  // a row with my sealed keys under someone else's public keys
  const evil = c.publicOf(keyPair('11'))

  server.answers['POST /prelogin'] = { salt: body.salt, kdf: KDF }
  server.answers['POST /me/keys'] = { keys: [ada, { ...evil, locked: ada.locked }] }
  server.sent = {}
  await auth.changePassword('ada@x.io', 'pw', 'new pw')
  const sent = server.sent['POST /me/password'] as { salt: string; locked: Record<string, string> }

  expect(Object.keys(sent.locked)).toEqual(['10'])
  const { dmKey: fresh } = await c.derive('new pw', sent.salt, KDF)

  expect(c.unlock(sent.locked['10'], fresh)).toEqual({ box: adaSecret.box, sign: adaSecret.sign })
}, 20000)
