// An encrypted dm between two clients, with real crypto and a fake server between them.
import sodium from 'libsodium-wrappers-sumo'
import { beforeEach, expect, it } from 'vitest'
import { createClient, type Client } from '../../src/core/client'
import { makeCrypto } from '../../src/core/crypto'
import type { Plain } from '../../src/core/e2e'
import type { Envelope, KeyRecord, Message } from '../../src/core/types'

await sodium.ready
const c = makeCrypto(sodium as never)
const UID = 'b'.repeat(32)

// what the server holds: each user's current key, the dm's messages and files
const keys: Record<string, KeyRecord & { has_recovery: boolean }> = {}
const secrets: Record<string, { authKey: string; dmKey: Uint8Array }> = {}
const sent: Message[] = []
const files = new Map<string, Uint8Array>()
const members = ['1', '2']
const calls: string[] = []
const refuse = { message: 0 } // answer keys_changed to this many sends

// ada and bob have keys from the start
beforeEach(async () => {
  sent.length = 0
  files.clear()
  calls.length = 0
  members.splice(0, members.length, '1', '2')
  refuse.message = 0

  for (const held of [keys, secrets]) for (const id in held) delete held[id]

  await newKey('1')
  await newKey('2')
})

// a new password and key pair for user id, as setup or a reset without the code makes it
async function newKey(id: string) {
  const { body, dmKey } = await c.credentials('pw' + id)

  keys[id] = {
    kid: c.keyId(body.key.box, body.key.sign),
    box: body.key.box,
    sign: body.key.sign,
    locked: body.key.locked,
    has_recovery: true,
  }
  secrets[id] = { authKey: body.auth_key, dmKey }
}

const userOf = (id: string) => ({
  id,
  email: `u${id}@x.io`,
  display_name: { '1': 'Ada', '2': 'Bob' }[id] ?? 'Carol',
  role: 'member',
  dnd: null,
  deactivated: false,
  avatar_url: null,
  key: keys[id] ? { kid: keys[id].kid, box: keys[id].box, sign: keys[id].sign } : null,
})

const answer = (status: number, body: unknown) => ({
  ok: status < 400,
  status,
  statusText: '',
  headers: { get: () => null },
  json: async () => body,
  arrayBuffer: async () => (body instanceof Uint8Array ? body.slice().buffer : new ArrayBuffer(0)),
})

// the server's check of an envelope: a copy for every member with a key, at their current kid
function keysOk(from: string, e: Envelope) {
  const want = members.filter((u) => keys[u]).map((u) => u + ':' + keys[u].kid)
  const got = e.keys.map((k) => k.user_id + ':' + k.kid)

  return (
    e.kid === keys[from].kid && want.length === got.length && want.every((k) => got.includes(k))
  )
}

function serverFor(id: string) {
  return async (url: string, init: { method: string; body?: unknown }) => {
    const path = url.replace('https://s/api', '').split('?')[0]
    const body = typeof init.body === 'string' ? JSON.parse(init.body) : init.body
    const route = `${init.method} ${path}`

    calls.push(`${id} ${route}`)

    if (route === 'GET /me')
      return answer(200, {
        ...userOf(id),
        workspace: { uid: UID, name: 'x' },
        limits: { 'message.max_chars': 100, 'upload.max_file_mb': 1 },
        license: null,
        pro_build: true,
      })

    if (route === 'GET /users') return answer(200, { users: ['1', '2', '3'].map(userOf) })

    if (route === 'GET /channels')
      return answer(200, {
        channels: [
          {
            id: '9',
            kind: 'dm',
            name: null,
            member_ids: [...members],
            last_seq: 0,
            last_read_seq: 0,
          },
        ],
      })

    if (route === 'POST /me/keys') {
      const k = keys[id]

      return answer(200, {
        key: k && { ...k, has_recovery: undefined },
        has_recovery: !!k?.has_recovery,
      })
    }

    if (route === 'POST /channels/9/messages' || route.startsWith('PATCH /messages/')) {
      if (!body.e2e) return answer(409, { error: 'dm_encrypted', message: 'dm_encrypted' })

      if (refuse.message-- > 0 || !keysOk(id, body.e2e))
        return answer(409, { error: 'keys_changed', message: 'keys_changed' })

      const old = sent.find((m) => m.id === path.split('/')[2])
      const m = {
        ...(old ?? {
          id: String(100 + sent.length),
          channel_id: '9',
          user_id: id,
          parent_id: null,
          seq: sent.length + 1,
          client_id: body.client_id,
          created_at: new Date().toISOString(),
          reply_count: 0,
          last_reply_at: null,
          reactions: [],
        }),
        body: '',
        edited_at: old ? new Date().toISOString() : null,
        deleted: false,
        files: [],
        e2e: body.e2e,
      } as Message

      if (old) sent[sent.indexOf(old)] = m
      else sent.push(m)

      return answer(200, m)
    }

    if (route === 'POST /files') {
      const fileId = String(files.size + 1)

      files.set(fileId, (body as { data: Uint8Array }).data)

      return answer(200, {
        id: fileId,
        name: 'encrypted',
        mime: 'application/octet-stream',
        size: 1,
      })
    }

    if (route.startsWith('GET /files/')) return answer(200, files.get(path.split('/')[2]))

    throw new Error('no route: ' + route)
  }
}

// a device of user id that has logged in; secure false is a page over http
async function device(id: string, secure = true): Promise<Client> {
  const m = new Map<string, string>()
  const kv = {
    get: (k: string) => m.get(k) ?? null,
    set: (k: string, v: string) => void m.set(k, v),
    remove: (k: string) => void m.delete(k),
    keys: () => [...m.keys()],
  }
  const client = createClient({
    server: 'https://s',
    secure,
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

  if (!keys[id]) await newKey(id)

  await client.state.loadMe()
  await client.e2e.rememberKeys(id, secrets[id].authKey, secrets[id].dmKey)
  await load(client)

  return client
}

// the people and channels come, and the client's effects take them in
async function load(client: Client) {
  await client.state.loadUsers()
  await client.state.loadChannels()
  client.e2e.sync()
}

const last = () => sent.at(-1)!
const posts = () => calls.filter((x) => x.includes('POST /channels/9/messages'))

it('sends an encrypted message and file that only the members open', async () => {
  const ada = await device('1')
  const bob = await device('2')
  const data = new Uint8Array(100_000).fill(7)
  const up = await ada.state.upload('9', {
    name: 'real.pdf',
    mime: 'application/pdf',
    size: data.length,
    data: 'not sent',
    bytes: async () => data,
  })

  // the server gets a blob it cannot read, the name stays inside the message
  expect(files.get(up.file.id)).not.toEqual(data)
  ada.state.send('9', null, 'hello bob', [{ id: up.file.id, name: 'real.pdf', sealed: up.sealed }])
  await new Promise((r) => setTimeout(r, 20))
  expect(ada.get().pending['c:9'] ?? []).toEqual([])
  expect(last().body).toBe('')
  expect(JSON.stringify(last())).not.toContain('hello')

  const got = bob.e2e.plainOf(last()) as Plain

  expect(got.body).toBe('hello bob')
  expect(await bob.state.openSealedFile(got.files![0])).toEqual(data)
  // carol is not in the dm: a copy shown to her device opens nothing
  const carol = await device('3')

  expect(carol.e2e.plainOf(last())).toBe('failed')
})

it('seals again to a key that changed, after keys_changed, and draws the line', async () => {
  const ada = await device('1')

  // bob resets without his code on another device; ada has not heard yet
  await newKey('2')
  ada.state.send('9', null, 'still there?')
  await new Promise((r) => setTimeout(r, 30))
  expect(posts()).toHaveLength(2)
  expect(ada.get().pending['c:9'] ?? []).toEqual([])
  expect(last().e2e!.keys.find((k) => k.user_id === '2')!.kid).toBe(keys['2'].kid)
  expect(ada.e2e.changesIn('9')).toHaveLength(1)

  // bob's new device reads it, but not what came before his reset
  const bob = await device('2')

  expect((bob.e2e.plainOf(last()) as Plain).body).toBe('still there?')
})

it('stops after a second keys_changed in a row', async () => {
  const ada = await device('1')

  refuse.message = 5
  ada.state.send('9', null, 'x')
  await new Promise((r) => setTimeout(r, 30))
  expect(posts()).toHaveLength(2)
  expect(ada.get().pending['c:9'][0].error).toMatch(/keep changing/)
})

it("sends nothing to a verified person's new key until it is approved", async () => {
  const ada = await device('1')

  ada.e2e.verifyCode('2', (await ada.e2e.securityCode('2'))!)
  await newKey('2')
  await load(ada)
  ada.state.send('9', null, 'secret')
  await new Promise((r) => setTimeout(r, 20))
  expect(posts()).toHaveLength(0)
  expect(ada.get().pending['c:9'][0].error).toMatch(/Approve Bob's new security code/)

  // the server answering keys_changed does not get around it either
  ada.e2e.approveKey('2')
  ada.state.retry(ada.get().pending['c:9'][0])
  await new Promise((r) => setTimeout(r, 20))
  expect(posts()).toHaveLength(1)
  expect(last().e2e!.keys.find((k) => k.user_id === '2')!.kid).toBe(keys['2'].kid)
})

it('keeps the files of an edit, and closes edits once the keys moved', async () => {
  const ada = await device('1')
  const bob = await device('2')

  ada.state.send('9', null, 'one')
  await new Promise((r) => setTimeout(r, 20))
  const m = last()

  await ada.state.editMessage(m, 'two')
  expect((bob.e2e.plainOf(last()) as Plain).body).toBe('two')
  expect(last().client_id).toBe(m.client_id)

  // bob's key changes: the text must not go to his new key as an edit
  await newKey('2')
  await load(ada)
  expect(ada.state.canEdit(last())).toBe(false)
  await expect(ada.state.editMessage(last(), 'three')).rejects.toThrow(
    /Can't edit: people or keys changed/,
  )
})

it('over http writes nothing to a dm and opens nothing', async () => {
  const ada = await device('1')
  const lan = await device('1', false)

  ada.state.send('9', null, 'hi')
  await new Promise((r) => setTimeout(r, 20))
  const count = calls.length

  expect(lan.e2e.plainOf(last())).toBe('http')
  lan.state.send('9', null, 'plain?')
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.slice(count).filter((x) => x.includes('/messages'))).toEqual([])
  expect(lan.get().pending['c:9'][0].error).toMatch(/do not work over http/)
})

it('never writes plain text to a dm the server now shows as a channel', async () => {
  const ada = await device('1')

  ada.state.putChannel({ ...ada.get().channels['9'], kind: 'private', name: 'x' })
  ada.state.send('9', null, 'hi')
  await new Promise((r) => setTimeout(r, 20))
  expect(posts()).toHaveLength(0)
  expect(ada.get().pending['c:9'][0]).toMatchObject({ encrypt: true })
  expect(ada.get().pending['c:9'][0].error).toMatch(/changed who is in this conversation/)
})
