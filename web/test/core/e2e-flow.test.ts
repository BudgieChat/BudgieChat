// An encrypted dm between two clients, with real crypto and a fake server between them.
import sodium from 'libsodium-wrappers-sumo'
import { beforeEach, expect, it } from 'vitest'
import { createClient, type Client } from '../../src/core/client'
import type { KeyRecord, Me, Message } from '../../src/core/types'

await sodium.ready

const UID = 'b'.repeat(32)

// what the two clients share, as a server would hold it
const keys: Record<string, KeyRecord[]> = {}
const pins: Record<string, string | null> = {}
const sent: Message[] = []
const files = new Map<string, Uint8Array>()
const salts: Record<string, { salt: string; authKey: string }> = {}
const members = ['1', '2']

// every test starts with an empty server
beforeEach(() => {
  sent.length = 0
  files.clear()

  for (const held of [keys, pins, salts]) for (const id in held) delete held[id]
})
const dm = (extra = {}) => ({
  id: '9',
  kind: 'dm',
  name: null,
  member_ids: members,
  last_seq: sent.length,
  last_read_seq: 0,
  encrypted: sent.length > 0,
  ...extra,
})
const userOf = (id: string) => ({
  id,
  email: `u${id}@x.io`,
  display_name: id === '1' ? 'Ada' : 'Bob',
  role: 'member',
  dnd: null,
  deactivated: false,
  avatar_url: null,
  key: keys[id]?.at(-1) ? { ...keys[id].at(-1)!, locked: undefined, created_at: undefined } : null,
})

function serverFor(id: string) {
  return async (url: string, init: { method: string; body?: unknown }) => {
    const path = url.replace('https://s/api', '').split('?')[0]
    const body = typeof init.body === 'string' ? JSON.parse(init.body) : init.body
    let answer: unknown
    const route = `${init.method} ${path}`

    if (route === 'GET /me') {
      answer = {
        ...userOf(id),
        workspace: { uid: UID, name: 'x' },
        limits: { 'message.max_chars': 100, 'upload.max_file_mb': 1 },
        license: null,
        pro_build: true,
      }
    } else if (route === 'GET /users') answer = { users: ['1', '2'].map(userOf) }
    else if (route === 'GET /channels')
      answer = {
        channels: [dm(), { ...dm(), id: '4', kind: 'public', name: 'general', encrypted: false }],
      }
    else if (route === 'POST /me/keys') answer = { keys: keys[id] }
    else if (route === 'GET /me/pins') answer = { pins: pins[id] ?? null }
    else if (route === 'PUT /me/pins') pins[id] = body.pins
    else if (route.startsWith('GET /users/')) answer = { keys: keys[path.split('/')[2]] }
    else if (route === 'POST /channels/9/messages') {
      const m = {
        id: String(100 + sent.length),
        channel_id: '9',
        user_id: id,
        parent_id: null,
        seq: sent.length + 1,
        client_id: body.client_id,
        body: body.body,
        edited_at: null,
        deleted: false,
        created_at: new Date().toISOString(),
        reply_count: 0,
        last_reply_at: null,
        reactions: [],
        files: [],
        e2e: body.e2e ?? null,
      }

      sent.push(m as Message)
      answer = m
    } else if (route === 'POST /files') {
      const fileId = String(files.size + 1)

      files.set(fileId, (body as { data: Uint8Array }).data)
      answer = { id: fileId, name: 'encrypted', mime: 'application/octet-stream', size: 1 }
    } else if (route.startsWith('GET /files/')) {
      const data = files.get(path.split('/')[2])!

      return {
        ok: true,
        status: 200,
        statusText: 'OK',
        headers: { get: () => null },
        json: async () => ({}),
        arrayBuffer: async () => data.slice().buffer,
      }
    } else throw new Error('no route: ' + route)

    return {
      ok: true,
      status: answer === undefined ? 204 : 200,
      statusText: 'OK',
      headers: { get: () => null },
      json: async () => answer,
      arrayBuffer: async () => new ArrayBuffer(0),
    }
  }
}

async function device(id: string): Promise<Client> {
  const m = new Map<string, string>()
  const kv = {
    get: (k: string) => m.get(k) ?? null,
    set: (k: string, v: string) => void m.set(k, v),
    remove: (k: string) => void m.delete(k),
    keys: () => [...m.keys()],
  }
  const client = createClient({
    server: 'https://s',
    token: 't' + id,
    device: { platform: 'ios', name: 'test' },
    platform: {
      fetch: serverFor(id) as never,
      openSocket: () => {
        throw new Error('no socket here')
      },
      storage: () => kv,
      secureStorage: () => kv,
      sodium: async () => sodium as never,
      randomBytes: (n) => sodium.randombytes_buf(n),
      form: (f) => f,
    },
  })
  // a new key pair, as a password makes one
  const c = await client.e2e.crypto()
  const { body, dmKey } = await c.credentials('pw' + id)

  keys[id] = [{ kid: id === '1' ? '10' : '20', ...body.key }]
  salts[id] = { salt: body.salt, authKey: body.auth_key }
  await client.state.loadMe()
  await client.state.loadUsers()
  await client.e2e.rememberKeys(id, body.auth_key, dmKey)

  return client
}

const read = async (client: Client, m: Message) => {
  for (let i = 0; i < 100; i++) {
    const p = client.e2e.plainOf(m)

    if (p !== 'pending') return p

    await new Promise((r) => setTimeout(r, 5))
  }

  throw new Error('still pending')
}

it('sends an encrypted message and file that only the other member opens', async () => {
  const ada = await device('1')
  const bob = await device('2')

  for (const c of [ada, bob]) {
    await c.state.loadUsers()
    await c.state.loadChannels()
    await c.e2e.loadPins()
  }

  const ch = ada.get().channels['9']

  // no license: encryption needs only keys and https
  expect(ada.get().me!.license).toBeNull()
  expect(ada.e2e.encrypts(ch)).toBe(true)
  // the first sight of bob's key is pinned
  expect(ada.e2e.blocked(ch)).toMatch(/Checking the key/)
  ada.e2e.pinNew(ch)
  await new Promise((r) => setTimeout(r, 20))
  // this device had no pins, so the user accepts it or compares codes first
  expect(ada.e2e.blocked(ch)).toMatch(/Accept the key of Bob/)
  expect(ada.e2e.unconfirmed(ch)).toEqual(['2'])
  await ada.e2e.trust('2', false)
  expect(ada.e2e.blocked(ch)).toBe('')
  expect(ada.get().e2e.pins['2'].verified).toBe(false)
  expect(JSON.stringify(ada.get())).not.toContain(salts['1'].authKey)

  // a file goes up as a blob the server cannot read
  const data = new Uint8Array(200_000).fill(7)
  const up = await ada.state.upload('9', {
    name: 'real.pdf',
    mime: 'application/pdf',
    size: data.length,
    data: 'not used',
    bytes: async () => data,
  })

  expect(up.file.name).toBe('encrypted')
  expect(up.sealed!.name).toBe('real.pdf')

  ada.state.send('9', null, 'secret *text*', [{ ...up.file, sealed: up.sealed }])
  await new Promise((r) => setTimeout(r, 20))
  const m = sent[0]

  expect(m.body).toBe('')
  expect(JSON.stringify(m)).not.toContain('secret')
  expect(ada.get().pending['c:9']).toEqual([])
  expect(ada.get().channels['9'].encrypted).toBe(true)

  // bob opens it: the first time he meets ada's key he pins it
  await bob.state.loadChannels()
  const opened = await read(bob, m)

  expect(opened).toMatchObject({ body: 'secret *text*' })
  const f = (opened as { files: never[] }).files[0] as { name: string }

  expect(f.name).toBe('real.pdf')
  expect(await bob.state.openSealedFile(f as never)).toEqual(data)

  // the writer reads their own message too
  expect(await read(ada, m)).toMatchObject({ body: 'secret *text*' })

  // the same message under another place does not open
  expect(await read(bob, { ...m, channel_id: '8' })).toBe('failed')
  // nor from someone else
  expect(await read(bob, { ...m, user_id: '3' })).toBe('failed')

  // my own message can be edited, but not one signed with a key only the server calls mine
  expect(ada.state.canEdit(m)).toBe(true)
  const c = await ada.e2e.crypto()
  const fake = {
    kid: '3',
    box: sodium.crypto_box_keypair().privateKey,
    sign: sodium.crypto_sign_keypair().privateKey,
  }

  keys['1'] = [{ ...c.publicOf(fake), locked: null }, ...keys['1']]
  const where = { channel_id: '9', parent_id: null, client_id: 'forged', sender_id: '1' }
  const e = c.seal({ body: 'forged', at: Date.now() }, where, fake, [
    { user_id: '1', kid: '10', box: keys['1'][1].box },
  ])
  const forged = { ...m, ...where, id: '990', user_id: '1', e2e: e }

  expect(await read(ada, forged)).toMatchObject({ body: 'forged', unchecked: true })
  expect(ada.state.canEdit(forged)).toBe(false)

  // both sides compute one security code
  const a = await ada.e2e.securityCode('2')
  const b = await bob.e2e.securityCode('1')

  expect(a!.code).toEqual(b!.code)
  await ada.e2e.trust('2', true, a!.key)
  expect(ada.e2e.isVerified(ch, '2')).toBe(true)
}, 30000)

// --- nothing leaves the device where writing is stopped ---

const settle = () => new Promise((r) => setTimeout(r, 20))

// ada and bob in the dm, each with the other's users and channels loaded
async function pair() {
  const ada = await device('1')
  const bob = await device('2')

  for (const c of [ada, bob]) {
    await c.state.loadUsers()
    await c.state.loadChannels()
    await c.e2e.loadPins()
  }

  return { ada, bob }
}

it('sends nothing while the key of the other member waits to be accepted', async () => {
  const { ada } = await pair()
  const before = sent.length

  ada.e2e.pinNew(ada.get().channels['9'])
  await settle()
  ada.state.send('9', null, 'for bob only')
  await settle()

  // it stays on screen with the reason, and the server saw nothing
  const [held] = ada.get().pending['c:9']

  expect(held).toMatchObject({ body: 'for bob only' })
  expect(held.error).toMatch(/Accept the key of Bob/)
  expect(sent).toHaveLength(before)

  // accepted: the same message goes out, sealed
  await ada.e2e.trust('2', false)
  ada.state.retry(held)
  await settle()
  expect(ada.get().pending['c:9']).toEqual([])
  expect(sent).toHaveLength(before + 1)
  expect(sent[before]).toMatchObject({ body: '', client_id: held.client_id })
  expect(sent[before].e2e).toBeTruthy()
  expect(JSON.stringify(sent[before])).not.toContain('for bob only')
}, 30000)

it('sends nothing after a checked key changed, until the new code is checked', async () => {
  const { ada } = await pair()
  const ch = () => ada.get().channels['9']

  ada.e2e.pinNew(ch())
  await settle()
  const code = await ada.e2e.securityCode('2')

  await ada.e2e.trust('2', true, code!.key)
  expect(ada.e2e.blocked(ch())).toBe('')

  // the server lists a new key for bob
  const c = await ada.e2e.crypto()
  const swapped = (await c.credentials('not bob')).body.key

  keys['2'] = [...keys['2'], { kid: '21', ...swapped }]
  await ada.state.loadUsers()
  const before = sent.length

  ada.state.send('9', null, 'only for the bob I checked')
  await settle()
  const [held] = ada.get().pending['c:9']

  expect(held.error).toMatch(/security code of Bob changed/)
  expect(sent).toHaveLength(before)

  // an upload is turned away there too, before any byte goes up
  const filesBefore = files.size

  await expect(
    ada.state.upload('9', {
      name: 'a.pdf',
      mime: 'application/pdf',
      size: 3,
      data: 'not used',
      bytes: async () => new Uint8Array(3),
    }),
  ).rejects.toThrow(/security code of Bob changed/)
  expect(files.size).toBe(filesBefore)

  // the new code compared: the held message goes out, sealed to the new key
  const again = await ada.e2e.securityCode('2')

  await ada.e2e.trust('2', true, again!.key)
  ada.state.retry(held)
  await settle()
  expect(sent).toHaveLength(before + 1)
  expect(sent[before].e2e!.keys.find((k) => k.user_id === '2')!.kid).toBe('21')
}, 30000)

it('does not send files with a message that would not match them', async () => {
  const { ada } = await pair()

  ada.e2e.pinNew(ada.get().channels['9'])
  await settle()
  await ada.e2e.trust('2', false)
  const before = sent.length
  const sealed = {
    id: '7',
    name: 'a.pdf',
    mime: 'application/pdf',
    size: 3,
    key: 'a2V5',
    header: 'aGVhZA==',
  }

  // a file that went up plain, into a dm that encrypts
  ada.state.send('9', null, 'see this', [{ id: '7', name: 'a.pdf' }])
  // a sealed blob, into a channel that does not: nobody there could open it
  ada.state.send('4', null, 'see this', [{ id: '7', name: 'encrypted', sealed }])
  await settle()

  for (const key of ['c:9', 'c:4']) {
    expect(ada.get().pending[key][0].error).toMatch(
      /Encryption changed since the files were uploaded/,
    )
  }

  expect(sent).toHaveLength(before)
}, 30000)

it('does not save an edit of an encrypted message as plain text', async () => {
  const { ada } = await pair()

  ada.e2e.pinNew(ada.get().channels['9'])
  await settle()
  await ada.e2e.trust('2', false)
  ada.state.send('9', null, 'first')
  await settle()
  const m = sent.at(-1)!

  expect(m.e2e).toBeTruthy()

  // the dm is gone from this client's list, so nothing here encrypts any more
  ada.store.set({ channels: {} })
  // the fake server has no route for an edit: reaching it would say "no route"
  await expect(ada.state.editMessage(m, 'second')).rejects.toThrow(/Encryption is off now/)
}, 30000)
