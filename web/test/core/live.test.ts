// Core against a real server: chat-backend, built and started here. It needs go.
import { execFileSync, spawn, type ChildProcess } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import sodium from 'libsodium-wrappers-sumo'
import { afterAll, afterEach, beforeAll, expect, it } from 'vitest'
import { createClient, type Client } from '../../src/core/client'
import type { KeyValueStore, Platform, SocketLike } from '../../src/core/adapters'
import type { LoginResult } from '../../src/core/types'
import { accounts, checkServer, normalizeServer } from '../../src/core/accounts'

const backend = new URL('../../../', import.meta.url).pathname
const hasGo = (() => {
  try {
    execFileSync('go', ['version'])

    return true
  } catch {
    return false
  }
})()

const PORT = 18000 + Math.floor(Math.random() * 1000)
const server = `http://127.0.0.1:${PORT}`
let proc: ChildProcess
let dir: string
let setupCode = ''

const memory = (): KeyValueStore => {
  const m = new Map<string, string>()

  return {
    get: (k) => m.get(k) ?? null,
    set: (k, v) => void m.set(k, v),
    remove: (k) => void m.delete(k),
    keys: () => [...m.keys()],
  }
}

function platform(): Platform {
  const plain = memory()
  const secure = memory()

  return {
    openSocket: (url, token) =>
      new (globalThis as any).WebSocket(url, {
        headers: { Authorization: `Bearer ${token}` },
      }) as SocketLike,
    storage: () => plain,
    secureStorage: () => secure,
    sodium: async () => {
      await sodium.ready

      return sodium as never
    },
    randomBytes: (n) => crypto.getRandomValues(new Uint8Array(n)),
    form: ({ name, mime, data }) => {
      const form = new FormData()

      form.append('file', new Blob([data as BlobPart], { type: mime }), name)

      return form
    },
  }
}

const newClient = (token: string | null = null) =>
  createClient({
    server,
    token,
    device: { platform: 'macos', name: 'core test' },
    platform: platform(),
  })

async function until(what: () => unknown, ms = 5000) {
  const end = Date.now() + ms

  for (;;) {
    const got = await what()

    if (got) return got

    if (Date.now() > end) throw new Error('timed out: ' + what.toString())

    await new Promise((r) => setTimeout(r, 20))
  }
}

// the workspace's first account, set up once; each test brings its own people
let admin: Client
let setUp: {
  before: unknown
  res: LoginResult
  after: unknown
  keyCount: number
  hasKey: boolean
}

beforeAll(async () => {
  if (!hasGo) return

  dir = mkdtempSync(join(tmpdir(), 'budgie-core-'))
  const bin = join(dir, 'chat')

  execFileSync('go', ['build', '-o', bin, './cmd/chat'], { cwd: backend })
  proc = spawn(bin, [], {
    env: {
      ...process.env,
      LISTEN_ADDR: `127.0.0.1:${PORT}`,
      DATA_DIR: dir,
      PUSH_MODE: 'log',
      CALL_PORT: 'off',
    },
  })

  const read = (b: Buffer) => {
    const m = /setup_code=(\w+)/.exec(String(b))

    if (m) setupCode = m[1]
  }

  proc.stdout!.on('data', read)
  proc.stderr!.on('data', read)
  await until(() => setupCode, 20000)

  const look = (url: string) => fetch(url)
  const before = await checkServer(look, normalizeServer(server))

  admin = newClient()
  const res = await admin.auth.setup({
    workspace_name: 'Acme',
    email: 'ada@example.com',
    display_name: 'Ada',
    nick: 'ada',
    setup_code: setupCode,
    password: 'Correct-horse-1',
  })

  setUp = {
    before,
    res,
    after: await checkServer(look, server),
    keyCount: admin.get().e2e.keyCount,
    hasKey: admin.e2e.hasMyKey(),
  }
  // every test invites its own people
  await admin.api.patchSettings({ 'write.burst': 1000, 'write.per_min': 6000 })
}, 120000)

afterAll(() => {
  proc?.kill()

  if (dir) rmSync(dir, { recursive: true, force: true })
})

// the clients a test started, stopped after it
const running: Client[] = []

afterEach(() => {
  for (const c of running.splice(0)) c.stop()
})

let people = 0

// person is someone new in the workspace, by an invite of the admin
async function person(name: string, password = 'Battery-staple-2') {
  const n = ++people
  const email = `${name.toLowerCase()}${n}@example.com`
  const invite = await admin.api.createInvite({ role: 'member', email })
  const client = newClient()
  const res = await client.auth.acceptInvite(invite.token, {
    email,
    display_name: name,
    nick: `${name.toLowerCase()}${n}`,
    password,
  })

  running.push(client)

  return { client, res, email, password }
}

async function started(c: Client) {
  if (!running.includes(c)) running.push(c)

  await c.start()
  await until(() => c.get().online)

  return c
}

// two new people, online, each with general on screen
async function pair() {
  const ada = await started((await person('Ada')).client)
  const bob = await started((await person('Bob')).client)

  await until(() => ada.get().users[bob.get().me!.id])

  for (const c of [ada, bob]) {
    const general = Object.values(c.get().channels).find((ch) => ch.name === 'general')!

    c.socket.setView(general.id)
    await c.state.openChannel(general.id)
  }

  return { ada, bob }
}

it.runIf(hasGo)('sets up a server, and sees it needs no setup after', () => {
  expect(setUp.before).toEqual({ needsSetup: true })
  expect(setUp.res.token).toBeTruthy()
  expect(setUp.res.user.display_name).toBe('Ada')
  expect(setUp.after).toEqual({ needsSetup: false })
  // the keys of the new password opened on this device
  expect(setUp.keyCount).toBe(1)
  expect(setUp.hasKey).toBe(true)
})

it.runIf(hasGo)('stores the account under the workspace uid', async () => {
  const me = admin.get().me!

  expect(me.workspace.uid).toMatch(/^[0-9a-f]{32}$/)
  const list = accounts(memory())

  await list.add({
    server,
    token: admin.api.token,
    userId: me.id,
    workspaceUid: me.workspace.uid,
    workspaceName: me.workspace.name,
    email: me.email,
    displayName: me.display_name,
  })
  expect((await list.findByWorkspace(me.workspace.uid))?.email).toBe('ada@example.com')
})

it.runIf(hasGo)(
  'brings a second person in with an invite',
  async () => {
    const ada = await started(admin)
    const invite = await ada.api.createInvite({ role: 'member', email: 'bob@example.com' })
    const bob = newClient()
    const res = await bob.auth.acceptInvite(invite.token, {
      email: 'bob@example.com',
      display_name: 'Bob',
      nick: 'bob',
      password: 'Battery-staple-2',
    })

    expect(res.user.display_name).toBe('Bob')
    await started(bob)
    await until(() => ada.get().users[res.user.id])
    expect(Object.values(bob.get().channels).map((c) => c.name)).toEqual(['general'])
  },
  30000,
)

it.runIf(hasGo)(
  'sends a message over REST and gets it over the socket',
  async () => {
    const { ada, bob } = await pair()
    const general = Object.values(ada.get().channels).find((c) => c.name === 'general')!

    ada.socket.setView(general.id)
    bob.socket.setView(general.id)
    await ada.state.openChannel(general.id)
    await bob.state.openChannel(general.id)

    ada.state.send(general.id, null, 'hello *bob*')
    await until(() => bob.get().pages[general.id].list.some((m) => m.body === 'hello *bob*'))
    await until(() => !ada.get().pending[`c:${general.id}`]?.length)
    const m = bob.get().pages[general.id].list.at(-1)!

    expect(m.user_id).toBe(ada.get().me!.id)

    // a reaction comes back through the event
    await bob.state.toggleReaction(m, '👍')
    await until(() =>
      ada
        .get()
        .pages[general.id].list.at(-1)!
        .reactions.some((r) => r.emoji === '👍'),
    )

    // a thread
    ada.state.send(general.id, m.id, 'in a thread')
    await bob.state.openThread(m.id, general.id)
    await until(() => bob.get().threads[m.id]?.replies.some((r) => r.body === 'in a thread'))

    // a search finds it
    await until(async () => (await bob.api.search('hello')).messages.length)
  },
  30000,
)

it.runIf(hasGo)(
  'uploads a file and sends it with a message',
  async () => {
    const { ada, bob } = await pair()
    const general = Object.values(ada.get().channels).find((c) => c.name === 'general')!
    const data = new TextEncoder().encode('a small file')
    const up = await ada.state.upload(general.id, {
      name: 'note.txt',
      mime: 'text/plain',
      size: data.length,
      data,
      bytes: async () => data,
    })

    expect(up.file.name).toBe('note.txt')
    ada.state.send(general.id, null, '', [up.file])
    await until(() =>
      bob.get().pages[general.id].list.some((m) => m.files.some((f) => f.id === up.file.id)),
    )
    expect(new TextDecoder().decode((await bob.api.fileBytes(up.file.id))!)).toBe('a small file')
  },
  15000,
)

it.runIf(hasGo)(
  'catches up after a drop with /sync',
  async () => {
    const { ada, bob } = await pair()
    const general = Object.values(ada.get().channels).find((c) => c.name === 'general')!

    // bob goes away the way a phone does, and comes back
    bob.socket.stop()
    await until(() => !bob.get().online)
    ada.state.send(general.id, null, 'while bob was away')
    await until(() => !ada.get().pending[`c:${general.id}`]?.length)
    bob.socket.start()
    await until(() => bob.get().online)
    await until(() =>
      bob.get().pages[general.id]?.list.some((m) => m.body === 'while bob was away'),
    )
  },
  15000,
)

it.runIf(hasGo)(
  'shows who is online, and typing',
  async () => {
    const { ada, bob } = await pair()
    const general = Object.values(ada.get().channels).find((c) => c.name === 'general')!
    const bobId = bob.get().me!.id

    ada.socket.watch([bobId])
    bob.socket.setView(general.id)
    ada.socket.setView(general.id)
    await new Promise((r) => setTimeout(r, 100))
    bob.socket.sendTyping(general.id)
    await until(() => ada.get().typing[`c:${general.id}`]?.includes(bobId))
  },
  15000,
)

it.runIf(hasGo)(
  'changes a password, and the old one stops working',
  async () => {
    const { client: bob, email } = await person('Bob', 'Battery-staple-2')

    await bob.auth.changePassword(email, 'Battery-staple-2', 'Battery-staple-3')
    const again = newClient()

    await expect(again.auth.login(email, 'Battery-staple-2')).rejects.toMatchObject({
      code: 'invalid_login',
    })
    const res = await again.auth.login(email, 'Battery-staple-3')

    expect(res.token).toBeTruthy()
    // the same key pair opens with the new password
    expect(again.get().e2e.keyCount).toBe(1)
  },
  60000,
)

it.runIf(hasGo)(
  'logs out: the session is gone and the socket told',
  async () => {
    const ada = await started((await person('Ada')).client)
    const token = ada.api.token
    let ended = ''
    const cfg = (ada as unknown as { config: { onSessionEnded?: (r: string) => void } }).config

    cfg.onSessionEnded = (r) => (ended = r)
    await ada.logout()
    expect(ended).toBe('logout')
    expect(ada.get().online).toBe(false)
    const res = await fetch(server + '/api/me', { headers: { Authorization: `Bearer ${token}` } })

    expect(res.status).toBe(401)
  },
  15000,
)
