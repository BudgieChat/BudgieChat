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
import type { Plain } from '../../src/core/e2e'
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

// secure: the server is on 127.0.0.1 over http, but the test plays an app on https
const newClient = (token: string | null = null) =>
  createClient({
    server,
    secure: true,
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
  noRecovery: boolean
}
// the recovery code setup showed; the others are saved at once
let adaCode = ''
const saved = async () => {}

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
  const res = await admin.auth.setup(
    {
      workspace_name: 'Acme',
      email: 'ada@example.com',
      display_name: 'Ada',
      nick: 'ada',
      setup_code: setupCode,
      password: 'Correct-horse-1',
    },
    async (code) => void (adaCode = code),
  )

  setUp = {
    before,
    res,
    after: await checkServer(look, server),
    keyCount: admin.get().e2e.keyCount,
    hasKey: admin.e2e.hasMyKey(),
    noRecovery: admin.get().e2e.noRecovery,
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
  const res = await client.auth.acceptInvite(
    invite.token,
    {
      email,
      display_name: name,
      nick: `${name.toLowerCase()}${n}`,
      password,
    },
    saved,
  )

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
  // the code was shown before the request, and the server keeps its lock
  expect(adaCode).toMatch(/^[0-9A-Z]{4}(-[0-9A-Z]{4}){5}-[0-9A-Z]{2}$/)
  expect(setUp.noRecovery).toBe(false)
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
    const res = await bob.auth.acceptInvite(
      invite.token,
      {
        email: 'bob@example.com',
        display_name: 'Bob',
        nick: 'bob',
        password: 'Battery-staple-2',
      },
      saved,
    )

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
  'writes an encrypted dm the server takes, and the other side opens it, its reply and its edit',
  async () => {
    const { ada, bob } = await pair()
    const bobId = bob.get().me!.id
    const dm = await ada.state.openDm([bobId])
    const data = new TextEncoder().encode('a secret file')
    const up = await ada.state.upload(dm.id, {
      name: 'plan.txt',
      mime: 'text/plain',
      size: data.length,
      data,
      bytes: async () => data,
    })

    ada.state.send(dm.id, null, 'hello bob', [
      { id: up.file.id, name: 'plan.txt', sealed: up.sealed },
    ])
    await until(() => !ada.get().pending[`c:${dm.id}`]?.length)
    expect(ada.get().pending[`c:${dm.id}`] ?? []).toEqual([])
    await until(() => bob.get().channels[dm.id])
    await bob.state.openChannel(dm.id)
    await until(() => bob.get().pages[dm.id]?.list.length)
    const m = bob.get().pages[dm.id].list.at(-1)!

    // the server got no text, and bob reads it
    expect(m.body).toBe('')
    await until(() => typeof bob.e2e.plainOf(m) === 'object')
    const opened = bob.e2e.plainOf(m) as Plain

    expect(opened.body).toBe('hello bob')
    expect(await bob.state.openSealedFile(opened.files![0])).toEqual(data)

    // a reply in its thread, and ada's edit keeps the file
    await bob.state.openThread(m.id, dm.id)
    bob.state.send(dm.id, m.id, 'got it')
    await ada.state.openThread(m.id, dm.id)
    await until(() => ada.get().threads[m.id]?.replies.length)
    expect(ada.e2e.plainOf(ada.get().threads[m.id].replies[0])).toEqual({
      body: 'got it',
      files: [],
    })
    await ada.state.editMessage(ada.get().threads[m.id].root, 'hello bob, again')
    await until(
      () =>
        (bob.e2e.plainOf(bob.get().pages[dm.id].list.at(-1)!) as Plain).body === 'hello bob, again',
    )
    expect((bob.e2e.plainOf(bob.get().pages[dm.id].list.at(-1)!) as Plain).files).toHaveLength(1)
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
    expect(again.get().e2e.alarm).toBe(false)
  },
  60000,
)

it.runIf(hasGo)(
  'makes a new recovery code that opens the key from a reset link, or resets without it',
  async () => {
    const { client: bob, email, res } = await person('Bob', 'Battery-staple-2')
    let code = ''

    await bob.auth.newRecoveryCode(email, 'Battery-staple-2', async (c) => void (code = c))
    const { token } = await admin.api.resetLink(res.user.id)
    const anon = newClient()
    const { key } = await anon.api.resetKey(token)
    const c = await anon.e2e.crypto()
    const opened = c.opened(
      c.unlock(key!.recovery_locked!, c.recoveryKey(c.parseRecoveryCode(code)!))!,
    )

    expect(opened.kid).toBe(bob.e2e.myKey()!.kid)
    expect(key!.kid).toBe(opened.kid)

    // the web resets without the code: a new key, which a login on bob's device adds
    await anon.auth.resetPassword(token, email, 'Battery-staple-4', saved)
    expect(anon.e2e.myKey()!.kid).not.toBe(opened.kid)
    await bob.auth.login(email, 'Battery-staple-4')
    expect(bob.get().e2e.keyCount).toBe(2)
    expect(bob.e2e.keyAlarm()).toBe(false)
    expect(bob.e2e.myKey()!.kid).toBe(anon.e2e.myKey()!.kid)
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

it.runIf(hasGo)(
  'reports a message and deletes the account',
  async () => {
    const { ada, bob } = await pair()
    const bobId = bob.get().me!.id
    const general = Object.values(bob.get().channels).find((c) => c.name === 'general')!

    bob.state.send(general.id, null, 'rude words')
    const m = (await until(() =>
      ada.get().pages[general.id].list.find((x) => x.body === 'rude words'),
    )) as { id: string }

    expect(await ada.api.reportMessage(m.id, { reason: 'spam', note: '' })).toEqual({
      created: true,
    })
    expect((await admin.api.reports()).reports[0]).toMatchObject({
      message_id: m.id,
      text: 'rude words',
      closed_by: null,
    })

    // the password is asked again, and a wrong one deletes nothing
    const wrong = await bob.auth.authKey(bob.get().me!.email, 'not it')

    await expect(bob.deleteAccount(wrong.authKey)).rejects.toMatchObject({ code: 'wrong_password' })
    expect(bob.get().online).toBe(true)
    const right = await bob.auth.authKey(bob.get().me!.email, 'Battery-staple-2')

    expect(await bob.api.verify(right.authKey)).toMatchObject({ messages: 1, only_admin: false })
    await bob.deleteAccount(right.authKey)
    expect(bob.api.token).toBeNull()
    await until(() => ada.get().users[bobId].deleted)
    await until(async () =>
      (await admin.api.erasures()).erasures.some((e) => e.user_id === bobId && e.finished_at),
    )
    await until(() => ada.get().pages[general.id].list.find((x) => x.id === m.id)?.deleted)
  },
  30000,
)
