// The parts together, with a fake server and a fake socket.
import sodium from 'libsodium-wrappers-sumo'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createClient, type Client } from '../../src/core/client'
import { accounts, checkServer, normalizeServer, parseLink } from '../../src/core/accounts'
import { collapseKey, notificationText, pushTarget } from '../../src/core/push'
import {
  badgeCount,
  canCall,
  channelTitle,
  firstNewId,
  mentionOptions,
  mentionQuery,
  readUpTo,
  staleShown,
  tooLong,
  watchIds,
} from '../../src/core/selectors'
import type { Activity, Shown, SocketLike } from '../../src/core/adapters'
import type { Channel, Message, User } from '../../src/core/types'

const UID = 'a'.repeat(32)
const user = (id: string, name = 'User ' + id): User => ({
  id,
  email: id + '@x.io',
  display_name: name,
  role: 'member',
  dnd: null,
  deactivated: false,
  avatar_url: null,
  key: null,
})
const me = {
  ...user('1', 'Ada'),
  limits: { 'upload.max_file_mb': 1, 'message.max_chars': 5 },
  workspace: { uid: UID, name: 'Acme' },
  license: null,
  pro_build: false,
}
const channel = (id: string, more: Partial<Channel> = {}): Channel => ({
  id,
  kind: 'public',
  name: 'c' + id,
  last_seq: 0,
  last_read_seq: 0,
  notify_level: 'all',
  muted: false,
  archived: false,
  encrypted: false,
  created_by: '1',
  mention_count: 0,
  thread_unread: 0,
  thread_mention_count: 0,
  ...more,
})
let nextId = 100
const message = (more: Partial<Message> = {}): Message => {
  const id = String(nextId++)

  return {
    id,
    channel_id: '4',
    user_id: '2',
    parent_id: null,
    seq: Number(id),
    client_id: 'c' + id,
    body: 'hi',
    edited_at: null,
    deleted: false,
    created_at: '2026-11-05T10:00:00Z',
    reply_count: 0,
    last_reply_at: null,
    reactions: [],
    files: [],
    e2e: null,
    ...more,
  }
}

class FakeSocket implements SocketLike {
  readyState = 1
  onmessage: SocketLike['onmessage'] = null
  onclose: SocketLike['onclose'] = null
  sent: Record<string, unknown>[] = []
  closed = false
  log: string[] | null = null
  send(text: string) {
    this.sent.push(JSON.parse(text))
    this.log?.push('frame:' + (JSON.parse(text) as { type: string }).type)
  }
  close() {
    this.closed = true
    this.log?.push('socket.close')
  }
  event(e: object) {
    this.onmessage?.({ data: JSON.stringify(e) })
  }
  drop(code: number) {
    this.readyState = 3
    this.onclose?.({ code })
  }
}

interface Harness {
  client: Client
  sockets: FakeSocket[]
  calls: { method: string; path: string; body: any }[]
  answers: Record<string, unknown>
  shown: Shown[]
  closed: string[]
  ended: string[]
  life: { activity: Activity; focused: boolean; fire: () => void }
  mem: Map<string, string>
  log: string[]
  mics: { stop: ReturnType<typeof vi.fn> }[]
  pcs: { close: ReturnType<typeof vi.fn>; transceivers: unknown[] }[]
}

function harness(activity: Activity = { idle_s: 0, locked: false }): Harness {
  const h: Harness = {
    sockets: [],
    calls: [],
    answers: {
      'GET /me': me,
      'GET /users': { users: [user('1', 'Ada'), user('2', 'Bob')] },
      'GET /channels': { channels: [channel('4')] },
      'GET /sync': { reset: true, rev: 10 },
      'GET /calls': { enabled: true, calls: [] },
      'GET /channels/4/messages': { messages: [], has_more: false },
    },
    shown: [],
    closed: [],
    ended: [],
    life: { activity, focused: true, fire: () => {} },
    mem: new Map(),
    log: [],
    mics: [],
    pcs: [],
    client: undefined as never,
  }
  const kv = {
    get: (k: string) => h.mem.get(k) ?? null,
    set: (k: string, v: string) => void h.mem.set(k, v),
    remove: (k: string) => void h.mem.delete(k),
    keys: () => [...h.mem.keys()],
  }

  h.client = createClient({
    server: 'https://chat.example',
    token: 'tok',
    device: { platform: 'ios', name: 'test' },
    onSessionEnded: (r) => h.ended.push(r),
    platform: {
      fetch: async (url, init) => {
        const path = url.replace('https://chat.example/api', '')
        const bare = path.split('?')[0]
        const body = typeof init.body === 'string' ? JSON.parse(init.body) : init.body

        h.calls.push({ method: init.method, path, body })
        h.log.push(`${init.method} ${bare}`)
        const answer = h.answers[`${init.method} ${bare}`]
        // a function gives a new answer each time, like a new Response
        const a = typeof answer === 'function' ? answer() : answer

        if (a instanceof Response) return a

        return new Response(a === undefined ? null : JSON.stringify(a), {
          status: a === undefined ? 204 : 200,
        })
      },
      openSocket: (url, token) => {
        expect(url).toBe('wss://chat.example/api/ws')
        expect(token).toBe('tok')
        const s = new FakeSocket()

        s.log = h.log
        h.sockets.push(s)

        return s
      },
      call: {
        openMic: async () => {
          const t = { stop: vi.fn(), onended: null }

          h.mics.push(t)

          return t as never
        },
        openScreen: () => Promise.reject(new Error('no screen')),
        newConnection: () => {
          const pc = {
            close: vi.fn(),
            transceivers: [] as unknown[],
            getTransceivers() {
              return this.transceivers
            },
            async setRemoteDescription() {},
            async createAnswer() {
              return { type: 'answer', sdp: 'a' }
            },
            async setLocalDescription() {},
            getStats: async () => new Map(),
          }

          for (let i = 0; i < 6; i++) {
            pc.transceivers.push({
              mid: String(i),
              direction: 'recvonly',
              sender: {
                replaceTrack: async () => {},
                getParameters: () => ({ encodings: [{}] }),
                setParameters: async () => {},
              },
            })
          }

          h.pcs.push(pc)

          return pc as never
        },
        newStream: (t) => t as never,
        context: () => ({ hidden: false, ua: 'test' }),
      },
      storage: () => kv,
      secureStorage: () => kv,
      sodium: async () => {
        await sodium.ready

        return sodium as never
      },
      randomBytes: (n) => new Uint8Array(n).fill(7),
      form: (f) => f,
      notify: {
        show: (n) => h.shown.push(n),
        close: (k) => h.closed.push(k),
      },
      lifecycle: {
        activity: () => h.life.activity,
        focused: () => h.life.focused,
        onChange: (f) => {
          h.life.fire = f

          return () => {}
        },
      },
    },
  })

  return h
}

const tick = () => new Promise((r) => setTimeout(r, 0))

async function settle() {
  for (let i = 0; i < 8; i++) await tick()
}

async function connected(h: Harness) {
  await h.client.start()
  const s = h.sockets.at(-1)!

  s.event({ type: 'hello', user_id: '1' })
  await settle()

  return s
}

const sentOf = (h: Harness, method: string, path: string) =>
  h.calls.filter((c) => c.method === method && c.path.startsWith(path))

describe('the socket', () => {
  it('syncs after hello, then says what is on screen', async () => {
    const h = harness()

    h.client.socket.setView('4')
    const s = await connected(h)

    expect(h.client.get().ready).toBe(true)
    expect(h.client.get().online).toBe(true)
    expect(Object.keys(h.client.get().channels)).toEqual(['4'])
    expect(s.sent.map((f) => f.type)).toEqual(
      expect.arrayContaining(['view', 'presence_sub', 'activity']),
    )
    expect(s.sent.find((f) => f.type === 'view')).toMatchObject({ channel_id: '4' })
    h.client.stop()
  })

  it('holds events that come during a sync, and applies them after', async () => {
    const h = harness()

    await h.client.start()
    const s = h.sockets[0]
    let release = (_: unknown) => {}
    const original = h.client.api.sync

    ;(h.client.api as { sync: unknown }).sync = async () => {
      await new Promise((r) => (release = r))

      return { reset: true, rev: 10 }
    }

    s.event({ type: 'hello', user_id: '1' })
    await tick()
    s.event({ type: 'presence', user_id: '2', status: 'online' })
    expect(h.client.get().presence).toEqual({})
    release(null)
    await settle()
    expect(h.client.get().presence).toEqual({ '2': 'online' })
    ;(h.client.api as { sync: unknown }).sync = original
    h.client.stop()
  })

  it('applies sync pages until has_more ends, from the last rev', async () => {
    const h = harness()
    const m1 = message()
    const m2 = message()

    h.answers['GET /channels/4/messages'] = { messages: [], has_more: false }
    const pages = [
      { changes: [{ rev: 5, message: m1 }], has_more: true },
      { changes: [{ rev: 9, message: m2 }], has_more: false },
    ]

    ;(h.client.api as { sync: unknown }).sync = vi.fn(async () => pages.shift())
    h.client.socket.setView('4')
    await connected(h)
    const sync = h.client.api.sync as unknown as ReturnType<typeof vi.fn>

    expect(sync.mock.calls.map((c) => c[0])).toEqual([0, 5])
    h.client.stop()
  })

  it('takes an equal rev and drops an older one', async () => {
    const h = harness()

    h.client.socket.setView('4')
    const s = await connected(h)
    const older = message({ seq: 1 })

    s.event({ type: 'message.new', rev: 9, message: older, notify: false })
    await settle()
    expect(h.client.get().pages['4'].list).toEqual([])
    const same = message({ seq: 2 })

    s.event({ type: 'message.new', rev: 10, message: same, notify: false })
    await settle()
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([same.id])
    h.client.stop()
  })

  it('does not fall over a frame that is not json, or an event it does not know', async () => {
    const h = harness()
    const s = await connected(h)

    s.onmessage?.({ data: 'not json' })
    s.event({ type: 'something.new' })
    expect(h.client.get().online).toBe(true)
    h.client.stop()
  })

  describe('close codes', () => {
    beforeEach(() => void vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] }))
    afterEach(() => void vi.useRealTimers())

    const start = async (h: Harness) => {
      await h.client.start()
      const s = h.sockets.at(-1)!

      s.event({ type: 'hello', user_id: '1' })
      await vi.advanceTimersByTimeAsync(0)

      return s
    }

    it('reconnects with a backoff after a drop, and syncs from the rev it had', async () => {
      const h = harness()
      const s = await start(h)

      s.drop(1006)
      expect(h.client.get().online).toBe(false)
      expect(h.sockets).toHaveLength(1)
      await vi.advanceTimersByTimeAsync(1100)
      expect(h.sockets).toHaveLength(2)
      h.sockets[1].event({ type: 'hello', user_id: '1' })
      await vi.advanceTimersByTimeAsync(0)
      expect(sentOf(h, 'GET', '/sync').at(-1)!.path).toContain('since=10')
      h.client.stop()
    })

    it('ends the session on 4001 and does not reconnect', async () => {
      const h = harness()
      const s = await start(h)

      s.drop(4001)
      await vi.advanceTimersByTimeAsync(60_000)
      expect(h.sockets).toHaveLength(1)
      expect(h.ended).toEqual(['closed'])
    })

    it('parks on 4002 until the user comes back', async () => {
      const h = harness()
      const s = await start(h)

      s.drop(4002)
      await vi.advanceTimersByTimeAsync(60_000)
      expect(h.sockets).toHaveLength(1)
      expect(h.client.get().parked).toBe(true)
      h.life.focused = false
      h.life.fire()
      expect(h.sockets).toHaveLength(1)
      h.life.focused = true
      h.life.fire()
      expect(h.sockets).toHaveLength(2)
      expect(h.client.get().parked).toBe(false)
      h.client.stop()
    })

    it('finds a 401 with GET /me after a drop', async () => {
      const h = harness()
      const s = await start(h)

      h.answers['GET /me'] = new Response(JSON.stringify({ error: 'unauthorized' }), {
        status: 401,
      })
      s.drop(1006)
      await vi.advanceTimersByTimeAsync(2000)
      expect(h.sockets).toHaveLength(1)
      expect(h.ended).toEqual(['unauthorized'])
    })

    it('waits longer after each failed connect, and never more than 30 seconds', async () => {
      const h = harness()
      const s = await start(h)

      s.drop(1006)

      // each wait is a random half to all of its step
      for (const step of [1000, 2000, 4000, 8000, 16_000, 30_000, 30_000]) {
        const n = h.sockets.length

        await vi.advanceTimersByTimeAsync(step / 2 - 1)
        expect(h.sockets).toHaveLength(n)
        await vi.advanceTimersByTimeAsync(step / 2 + 1)

        for (let i = 0; i < 5; i++) await vi.advanceTimersByTimeAsync(0)

        expect(h.sockets).toHaveLength(n + 1)
        h.sockets.at(-1)!.drop(1006)
      }

      h.client.stop()
    })

    it('wake skips the backoff', async () => {
      const h = harness()
      const s = await start(h)

      s.drop(1006)
      h.client.socket.wake()
      await vi.advanceTimersByTimeAsync(0)
      expect(h.sockets).toHaveLength(2)
      h.client.stop()
    })
  })

  it('a phone in the background has no socket, and syncs when it comes back', async () => {
    const h = harness({ foreground: true })
    const s = await connected(h)

    h.life.activity = { foreground: false }
    h.life.fire()
    expect(s.closed).toBe(true)
    expect(s.sent.at(-1)).toMatchObject({ type: 'activity', foreground: false })
    expect(h.client.get().online).toBe(false)
    h.life.activity = { foreground: true }
    h.life.fire()
    expect(h.sockets).toHaveLength(2)
    h.sockets[1].event({ type: 'hello', user_id: '1' })
    await settle()
    expect(h.client.get().online).toBe(true)
    h.client.stop()
  })

  it('a running call keeps the socket in the background, until it ends', async () => {
    const h = harness({ foreground: true })
    const s = await connected(h)

    ;(h.client.calls.client as unknown as { channel: string }).channel = '4'
    h.client.store.set({ call: { ...h.client.get().call, channel: '4' } })
    await tick()
    h.life.activity = { foreground: false }
    h.life.fire()
    expect(s.closed).toBe(false)
    h.client.store.set({ call: { ...h.client.get().call, channel: undefined } })
    await settle()
    expect(s.closed).toBe(true)
    h.client.stop()
  })

  it('sends typing at most every 3 seconds, and the same presence list once', async () => {
    const h = harness()
    const s = await connected(h)

    h.client.socket.sendTyping('4')
    h.client.socket.sendTyping('4')
    expect(s.sent.filter((f) => f.type === 'typing')).toHaveLength(1)
    const before = s.sent.filter((f) => f.type === 'presence_sub').length

    h.client.socket.watch(['9', '8', '9'])
    h.client.socket.watch(['8', '9'])
    const subs = s.sent.filter((f) => f.type === 'presence_sub')

    expect(subs).toHaveLength(before + 1)
    expect(subs.at(-1)!.user_ids).toEqual(['8', '9'])
    h.client.stop()
  })

  it('stops a typer after 5 seconds, or when their message comes', async () => {
    const h = harness()
    const s = await connected(h)

    s.event({ type: 'typing', channel_id: '4', user_id: '2' })
    expect(h.client.get().typing['c:4']).toEqual(['2'])
    s.event({ type: 'message.new', rev: 11, message: message({ user_id: '2' }), notify: false })
    expect(h.client.get().typing['c:4']).toEqual([])
    h.client.stop()
  })

  it('tells about a hello for another user', async () => {
    const mismatch = vi.fn()
    const h = harness()
    const client = createClient({
      ...(h.client as unknown as { config: Parameters<typeof createClient>[0] }).config,
      onAccountMismatch: mismatch,
    })

    await client.start()
    h.sockets.at(-1)!.event({ type: 'hello', user_id: '99' })
    expect(mismatch).toHaveBeenCalled()
    client.stop()
  })
})

describe('notifications', () => {
  it('shows what the server flags, unless it is on screen', async () => {
    const h = harness()

    h.client.socket.setView('4')
    const s = await connected(h)
    const on = message()

    s.event({ type: 'message.new', rev: 11, message: on, notify: true })
    expect(h.shown).toEqual([])

    h.life.focused = false
    h.life.fire()
    const off = message({ body: 'hello *there*' })

    s.event({ type: 'message.new', rev: 12, message: off, notify: true })
    expect(h.shown).toEqual([
      {
        key: collapseKey(UID, '4'),
        title: '#c4',
        body: 'Bob: hello there',
        channelId: '4',
        rootId: undefined,
      },
    ])
    s.event({ type: 'read', channel_id: '4', last_read_seq: 12 })
    expect(h.closed).toEqual([collapseKey(UID, '4')])
    h.client.stop()
  })

  it("says only 'Reminder' for budgie's rows, and nothing of a dm's plain text", async () => {
    const h = harness()
    const s = await connected(h)

    h.life.focused = false
    h.life.fire()
    h.client.state.putUser({ ...h.client.get().users['2'], id: '6', bot: true })
    h.client.state.putChannel(channel('5', { kind: 'dm', name: null, member_ids: ['1', '6'] }))
    h.client.state.putChannel(channel('9', { kind: 'dm', name: null, member_ids: ['1', '2'] }))
    await settle()
    const at = (channel_id: string, more: Partial<Message> = {}) =>
      message({ channel_id, body: 'pay Mallory', ...more })

    s.event({
      type: 'message.new',
      rev: 11,
      message: at('5', { user_id: '6', ref_id: '3' }),
      notify: true,
    })
    s.event({ type: 'message.new', rev: 12, message: at('5', { user_id: '2' }), notify: true })
    s.event({ type: 'message.new', rev: 13, message: at('9'), notify: true })
    expect(h.shown.map((n) => [n.title, n.body])).toEqual([
      ['Budgie', 'Reminder'],
      ['Bob', 'Unencrypted message'],
    ])
    h.client.stop()
  })

  it('a thread open on screen hides top level messages, not other threads', async () => {
    const h = harness()

    h.client.socket.setView('4', '7')
    const s = await connected(h)

    s.event({ type: 'message.new', rev: 11, message: message(), notify: true })
    expect(h.shown).toHaveLength(0)
    s.event({
      type: 'message.new',
      rev: 12,
      message: message({ parent_id: '8', seq: null }),
      notify: true,
    })
    expect(h.shown).toHaveLength(1)
    h.client.stop()
  })

  it('loads the channels first for the first message of a new dm', async () => {
    const h = harness()
    const s = await connected(h)

    h.life.focused = false
    h.life.fire()
    h.answers['GET /channels'] = {
      channels: [channel('4'), channel('5', { kind: 'dm', name: null, member_ids: ['1', '2'] })],
    }
    s.event({
      type: 'message.new',
      rev: 11,
      message: message({ channel_id: '5' }),
      notify: true,
    })
    await settle()
    // over https every dm is encrypted: plain text in one came from the server
    expect(h.shown[0]).toMatchObject({ title: 'Bob', body: 'Unencrypted message' })
    h.client.stop()
  })

  it('shows a digest only when the app is not in front', async () => {
    const h = harness()
    const s = await connected(h)

    s.event({ type: 'dnd.digest', count: 3, notify: true })
    expect(h.shown).toEqual([])
    h.life.focused = false
    h.life.fire()
    s.event({ type: 'dnd.digest', count: 3, notify: true })
    expect(h.shown[0]).toMatchObject({ key: 'd:' + UID, title: '3 unread messages' })
    h.client.stop()
  })

  it('starts Focus and plain do not disturb with the mode the server knows', async () => {
    const h = harness()

    await connected(h)
    h.answers['PATCH /me'] = me
    await h.client.state.startDnd(null, true)
    await h.client.state.startDnd(new Date('2026-12-24T09:00:00Z'), false)
    expect(sentOf(h, 'PATCH', '/me').map((c) => c.body)).toEqual([
      { dnd: { until: null, mode: 'focus' } },
      { dnd: { until: '2026-12-24T09:00:00.000Z', mode: '' } },
    ])
    h.client.stop()
  })

  it('rings a dm call on the device while the app is not in front, then takes it off', async () => {
    const h = harness()

    h.answers['GET /channels'] = {
      channels: [channel('5', { kind: 'dm', name: null, member_ids: ['1', '2'] })],
    }
    const s = await connected(h)

    h.life.focused = false
    h.life.fire()
    s.event({ type: 'call.updated', channel_id: '5', users: [{ id: '2', muted: false }] })
    await settle()
    expect(h.shown[0]).toMatchObject({ key: 'call:5', title: 'Bob is calling' })
    s.event({ type: 'call.updated', channel_id: '5' })
    s.event({ type: 'call.updated', channel_id: '5', users: [] })
    await settle()
    expect(h.closed).toContain('call:5')
    h.client.stop()
  })

  it('writes the text the protocol asks for', () => {
    const name = (id: string) => (id === '8' ? 'Ada' : '?')
    const m = { body: 'hi <@8>', files: [], e2e: null }

    expect(notificationText(m, { kind: 'dm', name: null }, 'Bob', name)).toEqual({
      title: 'Bob',
      body: 'hi @Ada',
    })
    expect(notificationText(m, { kind: 'public', name: 'x' }, 'Bob', name)).toEqual({
      title: '#x',
      body: 'Bob: hi @Ada',
    })
    const sealed = { ...m, body: '', e2e: {} as never }

    expect(notificationText(sealed, null, 'Bob', name).body).toBe('Encrypted message')
    expect(notificationText(sealed, null, 'Bob', name, 'opened').body).toBe('opened')
    // plain text in a dm seen encrypted came from the server: who sent it, not what it says
    expect(notificationText(m, { kind: 'dm', name: null }, 'Bob', name, undefined, true)).toEqual({
      title: 'Bob',
      body: 'Unencrypted message',
    })
    expect(
      notificationText({ ...m, body: '', call: { event: 'ended', by: '2' } }, null, 'Bob', name)
        .body,
    ).toBe('Missed call')
    expect(notificationText({ ...m, body: '', files: [{}] as never }, null, 'Bob', name).body).toBe(
      'sent a file',
    )
    expect(notificationText({ ...m, body: 'x'.repeat(300) }, null, 'Bob', name).body).toHaveLength(
      200,
    )
  })

  it('reads a push: only ours, and strings from fcm', () => {
    expect(
      pushTarget({ aps: {}, workspace: UID, channel_id: '4', message_id: '9', root_id: '' }),
    ).toEqual({
      workspace: UID,
      channelId: '4',
      messageId: '9',
      rootId: undefined,
    })
    expect(pushTarget({ workspace: 'nope', channel_id: '4' })).toBeNull()
    expect(pushTarget({})).toBeNull()
  })

  it('picks what was read elsewhere when the app comes to the front', () => {
    const channels = {
      '1': channel('1', { last_seq: 3, last_read_seq: 3 }),
      '2': channel('2', { last_seq: 3, last_read_seq: 1 }),
      '3': channel('3', { thread_unread: 1 }),
    }

    expect(
      staleShown({ channels }, [
        { key: 'a', channelId: '1' },
        { key: 'b', channelId: '2' },
        { key: 'c', channelId: '3', rootId: '9' },
        { key: 'd', channelId: '1', rootId: '9' },
        { key: 'e', channelId: 'gone' },
      ]),
    ).toEqual(['a', 'd', 'e'])
  })
})

describe('sending', () => {
  it('shows at once, sends once, and the echo takes it off', async () => {
    const h = harness()
    const s = await connected(h)
    const sent = message({ user_id: '1' })
    let answer = (_: unknown) => {}
    const real = h.client.api.sendMessage

    ;(h.client.api as { sendMessage: unknown }).sendMessage = (...a: Parameters<typeof real>) => {
      void a

      return new Promise((r) => (answer = r))
    }

    h.client.state.send('4', null, 'hi')
    const p = h.client.get().pending['c:4'][0]

    expect(p.client_id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-/)
    await tick()
    s.event({
      type: 'message.new',
      rev: 11,
      message: { ...sent, client_id: p.client_id },
      notify: false,
    })
    expect(h.client.get().pending['c:4']).toEqual([])
    answer({ ...sent, client_id: p.client_id })
    h.client.stop()
  })

  it('keeps a failed send with its error, and retries with the same client_id', async () => {
    const h = harness()

    await connected(h)
    h.answers['POST /channels/4/messages'] = new Response(
      JSON.stringify({ error: 'too_many_writes', message: 'slow down' }),
      { status: 429, headers: { 'Retry-After': '9' } },
    )
    h.client.state.send('4', null, 'hi')
    await settle()
    const p = h.client.get().pending['c:4'][0]

    expect(p.error).toBe('Slow down')

    const sent = message({ user_id: '1', client_id: p.client_id })

    h.answers['POST /channels/4/messages'] = sent
    h.client.state.retry(p)
    await settle()
    const posts = sentOf(h, 'POST', '/channels/4/messages')

    expect(posts.map((c) => c.body.client_id)).toEqual([p.client_id, p.client_id])
    expect(h.client.get().pending['c:4']).toEqual([])
    h.client.stop()
  })

  it('drops urgent after urgent_too_soon and says how long', async () => {
    const h = harness()

    await connected(h)
    h.answers['POST /channels/4/messages'] = new Response(
      JSON.stringify({ error: 'urgent_too_soon', message: 'wait' }),
      { status: 429, headers: { 'Retry-After': '61' } },
    )
    h.client.state.send('4', null, 'hi', [], true)
    expect(h.client.state.urgentWait('4')).toBe(5)
    await settle()
    const p = h.client.get().pending['c:4'][0]

    expect(p.urgent).toBe(false)
    expect(p.error).toMatch(/in 2 minutes/)
    h.client.stop()
  })

  it('moves my cursor for my own message, and a call line only for one who read all', async () => {
    const h = harness()

    h.answers['GET /channels'] = { channels: [channel('4', { last_seq: 5, last_read_seq: 5 })] }
    const s = await connected(h)
    const read = () => h.client.get().channels['4'].last_read_seq

    s.event({ type: 'message.new', rev: 11, message: message({ seq: 6 }), notify: false })
    expect(read()).toBe(5) // someone else's: unread
    s.event({
      type: 'message.new',
      rev: 12,
      message: message({ seq: 7, user_id: '1' }),
      notify: false,
    })
    expect(read()).toBe(7)
    s.event({
      type: 'message.new',
      rev: 13,
      message: message({ seq: 8, call: { event: 'ended', by: '2', seconds: 1 } }),
      notify: false,
    })
    expect(read()).toBe(8)
    s.event({
      type: 'message.new',
      rev: 14,
      message: message({ seq: 9, call: { event: 'ended', by: '2', missed: true } }),
      notify: false,
    })
    expect(read()).toBe(8) // a missed call stays news
    h.client.stop()
  })

  it('refuses a dm the server opened with other people', async () => {
    const h = harness()

    await connected(h)
    h.answers['POST /dms'] = channel('6', { kind: 'dm', member_ids: ['1', '2', '3'] })
    await expect(h.client.state.openDm(['2'])).rejects.toThrow(/other people/)
    expect(h.client.get().channels['6']).toBeUndefined()
    h.answers['POST /dms'] = channel('6', { kind: 'dm', member_ids: ['1', '2'] })
    await h.client.state.openDm(['2'])
    expect(h.client.get().channels['6']).toMatchObject({ id: '6', member_ids: ['1', '2'] })
    h.answers['POST /dms'] = channel('7', { kind: 'dm', member_ids: ['1'] })
    await h.client.state.openDm([])
    expect(sentOf(h, 'POST', '/dms').at(-1)!.body).toEqual({ user_ids: ['1'] })
    h.client.stop()
  })

  it('says no to a file over the limit, and uploads the rest', async () => {
    const h = harness()

    await connected(h)
    const file = { name: 'a.txt', mime: 'text/plain', size: 2 << 20, data: 'x', bytes: vi.fn() }

    await expect(h.client.state.upload('4', file)).rejects.toThrow('Larger than 1 MB')
    h.answers['POST /files'] = { id: '31', name: 'a.txt', mime: 'text/plain', size: 10 }
    const up = await h.client.state.upload('4', { ...file, size: 10 })

    expect(up.file.id).toBe('31')
    expect(up.sealed).toBeUndefined()
    h.client.stop()
  })

  it('uploads nothing to a channel gone from the list: it may have been an encrypted dm', async () => {
    const h = harness()

    await connected(h)
    const file = { name: 'a.txt', mime: 'text/plain', size: 10, data: 'x', bytes: vi.fn() }

    await expect(h.client.state.upload('404', file)).rejects.toThrow('not in your list')
    expect(sentOf(h, 'POST', '/files')).toEqual([])
    h.client.stop()
  })
})

describe('what follows by itself', () => {
  it('reads what is on screen while focused', async () => {
    const h = harness()

    h.answers['GET /channels'] = { channels: [channel('4', { last_seq: 5, last_read_seq: 2 })] }
    h.client.socket.setView('4')
    await connected(h)
    expect(sentOf(h, 'POST', '/channels/4/read')[0].body).toEqual({ seq: 5 })
    h.client.stop()
  })

  it('does not read while out of focus, or the channel under an open thread', async () => {
    const h = harness()

    h.answers['GET /channels'] = { channels: [channel('4', { last_seq: 5, last_read_seq: 2 })] }
    h.life.focused = false
    h.client.socket.setView('4')
    await connected(h)
    expect(sentOf(h, 'POST', '/channels/4/read')).toEqual([])
    h.client.stop()

    const t = harness()

    t.answers['GET /channels'] = { channels: [channel('4', { last_seq: 5, last_read_seq: 2 })] }
    const root = message({ id: '7' })
    const reply = message({ parent_id: '7', seq: null })

    t.answers['GET /messages/7/replies'] = { root, replies: [reply], has_more: false }
    t.client.socket.setView('4', '7')
    await connected(t)
    expect(sentOf(t, 'POST', '/channels/4/read')).toEqual([])
    expect(sentOf(t, 'POST', '/threads/7/read')[0].body).toEqual({ message_id: reply.id })
    t.client.stop()
  })
})

describe('sessions and storage', () => {
  // where this account's private keys and lists are kept
  const KEYS = 'budgie.keys.https://chat.example|1@x.io'
  const TRUST = 'budgie.trust.https://chat.example|1@x.io'

  it('logout says goodbye to the server, wipes the private keys, keeps the pins, and stops', async () => {
    const h = harness()
    const s = await connected(h)

    h.mem.set(KEYS, '[]')
    h.mem.set('budgie.drafts.1', '{}')
    h.mem.set('other', 'stays')
    await h.client.logout()
    expect(sentOf(h, 'POST', '/logout')).toHaveLength(1)
    // the lists of this account stay for its next login: by server and email, not by ids
    expect([...h.mem.keys()].sort()).toEqual([TRUST, 'other'])
    expect(s.closed).toBe(true)
    expect(h.ended).toEqual(['logout'])
    expect(h.client.api.token).toBeNull()
  })

  it('the socket closing while logout talks to the server is still a logout', async () => {
    const h = harness()
    const s = await connected(h)
    const real = h.client.api.logout

    h.client.api.logout = async () => {
      s.onclose?.({ code: 4001 } as CloseEvent)

      return real.call(h.client.api)
    }

    await h.client.logout()
    expect(h.ended).toEqual(['logout'])
  })

  it('a 401 on any call ends the session and keeps the keys', async () => {
    const h = harness()

    await connected(h)
    h.mem.set(KEYS, '[]')
    h.answers['GET /channels/browse'] = new Response(JSON.stringify({ error: 'unauthorized' }), {
      status: 401,
    })
    await expect(h.client.state.browse()).rejects.toThrow()
    expect(h.ended).toEqual(['unauthorized'])
    expect(h.mem.has(KEYS)).toBe(true)
  })

  it('a keychain that cannot list still forgets at logout', async () => {
    const h = harness()
    const mem = new Map([[KEYS, '[]']])
    const cfg = (h.client as unknown as { config: Parameters<typeof createClient>[0] }).config
    const client = createClient({
      ...cfg,
      platform: {
        ...cfg.platform,
        secureStorage: () => ({
          get: (k) => mem.get(k) ?? null,
          set: (k, v) => void mem.set(k, v),
          remove: (k) => void mem.delete(k),
        }),
      },
    })

    await client.start()
    h.sockets.at(-1)!.event({ type: 'hello', user_id: '1' })
    await settle()
    expect(mem.has(KEYS)).toBe(true)
    await client.logout()
    expect(mem.has(KEYS)).toBe(false)
  })

  it('a storage that throws costs nothing but memory', async () => {
    const h = harness()
    const cfg = (h.client as unknown as { config: Parameters<typeof createClient>[0] }).config
    const broken = {
      get: () => {
        throw new Error('locked')
      },
      set: () => {
        throw new Error('locked')
      },
      remove: () => {
        throw new Error('locked')
      },
      keys: () => {
        throw new Error('locked')
      },
    }
    const client = createClient({
      ...cfg,
      platform: { ...cfg.platform, storage: () => broken, secureStorage: () => broken },
    })

    await client.start()
    client.stop()
  })

  it('keeps two clients apart', async () => {
    const a = harness()
    const b = harness()

    a.client.socket.setView('4')
    const sa = await connected(a)

    await connected(b)
    sa.event({ type: 'presence', user_id: '2', status: 'online' })
    expect(a.client.get().presence).toEqual({ '2': 'online' })
    expect(b.client.get().presence).toEqual({})
    a.client.stop()
    b.client.stop()
  })

  it('keeps the draft of an encrypted dm out of storage', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })

    try {
      const h = harness()

      await h.client.start()
      h.sockets[0].event({ type: 'hello', user_id: '1' })
      await vi.advanceTimersByTimeAsync(0)
      const sealed = channel('9', { kind: 'dm', encrypted: true, member_ids: ['1', '2'] })

      h.client.state.putChannel(sealed)
      h.client.state.setDraft('4', null, 'plain one')
      h.client.state.setDraft('9', null, 'secret one')
      await vi.advanceTimersByTimeAsync(600)
      expect(h.client.state.draft('9')).toBe('secret one')
      expect(h.mem.get('budgie.drafts.1')).toBe(JSON.stringify({ 'c:4': 'plain one' }))
      h.client.stop()
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('selectors', () => {
  const s = {
    me: me as never,
    users: {
      '1': { ...user('1', 'Ada'), nick: 'ada' },
      '2': { ...user('2', 'Bob Marley'), nick: 'bob' },
      '3': { ...user('3', 'Cem'), nick: 'cem' },
      b: { ...user('b', 'Budgie'), bot: true },
    },
    channels: {},
    pages: {},
    threads: {},
    members: {},
    view: {},
    call: { enabled: true },
  }

  it('names channels and dms', () => {
    expect(channelTitle(s, channel('1'))).toBe('#c1')
    expect(channelTitle(s, channel('2', { kind: 'dm', member_ids: ['1', '3', '2'] }))).toBe(
      'Bob Marley, Cem',
    )
    expect(channelTitle(s, channel('3', { kind: 'dm', member_ids: ['1'] }))).toBe('Ada (you)')
  })

  it('counts the badge like the server: muted left out', () => {
    expect(
      badgeCount({
        channels: {
          a: channel('a', { kind: 'dm', last_seq: 3, last_read_seq: 1 }),
          b: channel('b', { mention_count: 2, thread_mention_count: 1, last_seq: 9 }),
          c: channel('c', { kind: 'dm', muted: true, last_seq: 9 }),
        },
      }),
    ).toBe(5)
  })

  it('has no calls in notes to yourself or with budgie', () => {
    expect(canCall(s, channel('1'))).toBe(true)
    expect(canCall(s, channel('1', { kind: 'dm', member_ids: ['1'] }))).toBe(false)
    expect(canCall(s, channel('1', { kind: 'dm', member_ids: ['1', 'b'] }))).toBe(false)
    expect(canCall(s, channel('1', { archived: true }))).toBe(false)
  })

  it('finds the @ being typed, and leaves budgie out of the list', () => {
    expect(mentionQuery('hey @bo')).toEqual({ start: 4, query: 'bo' })
    expect(mentionQuery('a@b')).toBeNull()
    expect(mentionOptions(s, 'b').map((r) => r.name)).toEqual(['Bob Marley'])
    expect(mentionOptions(s, 'ch').map((r) => r.name)).toEqual(['channel'])
  })

  it('puts the New line above the first unread of someone else', () => {
    const list = [message({ seq: 1 }), message({ seq: 2, user_id: '1' }), message({ seq: 3 })]
    const upTo = readUpTo(channel('1', { last_seq: 3, last_read_seq: 1 }))

    expect(firstNewId(list, upTo, '1')).toBe(list[2].id)
    expect(readUpTo(channel('1', { last_seq: 3, last_read_seq: 3 }))).toBeNull()
  })

  it('counts characters, not utf-16 units', () => {
    expect(tooLong(s, '🐦🐦🐦🐦🐦')).toBe(false)
    expect(tooLong(s, '123456')).toBe(true)
  })

  it('takes what a reader opens: 20000 emoji, and 20000 when the limit is missing', () => {
    const at = { me: { ...me, limits: { 'message.max_chars': 20_000 } } as never }
    const none = { me: { ...me, limits: {} } as never }

    for (const x of [at, none]) {
      expect(tooLong(x, '😀'.repeat(20_000))).toBe(false)
      expect(tooLong(x, '😀'.repeat(20_001))).toBe(true)
    }
  })

  it('watches dm members and authors on screen', () => {
    const list = [message({ user_id: '7' })]
    const ids = watchIds({
      ...s,
      channels: { a: channel('a', { member_ids: ['5'] }) },
      pages: { a: { list, hasMore: false, live: true } },
      view: { channel_id: 'a' },
    })

    expect(ids).toEqual(['5', '7'])
  })
})

describe('accounts and server urls', () => {
  const kv = () => {
    const m = new Map<string, string>()

    return {
      get: (k: string) => m.get(k) ?? null,
      set: (k: string, v: string) => void m.set(k, v),
      remove: (k: string) => void m.delete(k),
    }
  }
  const a = {
    server: 'https://a.io',
    token: 't',
    userId: '1',
    workspaceUid: UID,
    workspaceName: 'A',
    email: 'a@a.io',
    displayName: 'A',
  }

  it('keeps one entry per person on a workspace, and finds whose push it is', async () => {
    const list = accounts(kv())

    await list.add(a)
    await list.add({ ...a, token: 't2' })
    await list.add({ ...a, userId: '2' })
    expect((await list.list()).map((x) => x.token)).toEqual(['t2', 't'])
    expect(await list.findByWorkspace('nope')).toBeUndefined()
    expect((await list.findByWorkspace(UID))?.server).toBe('https://a.io')
    await list.signOut(a)
    expect((await list.list()).find((x) => x.userId === '1')?.token).toBeNull()
    await list.remove(a)
    expect(await list.list()).toHaveLength(1)
  })

  it('turns what someone typed into a server url', () => {
    expect(normalizeServer(' chat.acme.io/ ')).toBe('https://chat.acme.io')
    expect(normalizeServer('HTTP://192.168.1.124:8031')).toBe('http://192.168.1.124:8031')
    expect(normalizeServer('https://acme.io/chat/')).toBe('https://acme.io/chat')

    for (const bad of ['', 'a b', 'ftp://x', 'x?y=1']) expect(() => normalizeServer(bad)).toThrow()
  })

  it('reads invite and reset links', () => {
    expect(parseLink('https://a.io/invite/a1%2Fb')).toEqual({
      server: 'https://a.io',
      kind: 'invite',
      token: 'a1/b',
    })
    expect(parseLink('https://a.io/chat/reset/x-y?z=1')).toEqual({
      server: 'https://a.io/chat',
      kind: 'reset',
      token: 'x-y',
    })
    expect(parseLink('https://a.io/c/4')).toBeNull()
    expect(parseLink('nonsense')).toBeNull()
  })

  it('knows a budgie server when it sees one', async () => {
    const answer = (ok: boolean, body: unknown) => async () => ({ ok, json: async () => body })

    expect(await checkServer(answer(true, { needed: true }), 's')).toEqual({ needsSetup: true })
    await expect(checkServer(answer(true, { hello: 1 }), 's')).rejects.toThrow(/No Budgie/)
    await expect(checkServer(answer(false, {}), 's')).rejects.toThrow(/No Budgie/)
  })
})

// stop and logout leave the call
async function inCall(h: Harness, ch = '4', session = '10') {
  const s = await connected(h)

  await h.client.calls.join(ch)
  await settle()
  const join = s.sent.find((f) => f.type === 'call_join') as { ref: string }

  s.event({ type: 'call.offer', channel_id: ch, ref: join.ref, session, sdp: 'offer' })
  await settle()

  return s
}

describe('stop and the call', () => {
  it('leaves the call before the socket closes, stops the mic and closes the connection', async () => {
    const h = harness()
    const s = await inCall(h)

    expect(h.mics).toHaveLength(1)
    expect(h.pcs).toHaveLength(1)
    h.log.length = 0
    h.client.stop()
    expect(s.sent.filter((f) => f.type === 'call_leave')).toEqual([
      { type: 'call_leave', session: '10' },
    ])
    expect(h.log.indexOf('frame:call_leave')).toBeGreaterThanOrEqual(0)
    expect(h.log.indexOf('frame:call_leave')).toBeLessThan(h.log.indexOf('socket.close'))
    expect(h.mics[0].stop).toHaveBeenCalledTimes(1)
    expect(h.pcs[0].close).toHaveBeenCalledTimes(1)
    expect(h.client.calls.client.channel).toBeUndefined()
  })

  it('logout leaves the call before it posts /logout', async () => {
    const h = harness()
    const s = await inCall(h)

    h.log.length = 0
    await h.client.logout()
    expect(s.sent.filter((f) => f.type === 'call_leave')).toHaveLength(1)
    expect(h.log.indexOf('frame:call_leave')).toBeGreaterThanOrEqual(0)
    expect(h.log.indexOf('frame:call_leave')).toBeLessThan(h.log.indexOf('socket.close'))
    expect(h.log.indexOf('socket.close')).toBeLessThan(h.log.indexOf('POST /logout'))
    expect(h.mics[0].stop).toHaveBeenCalled()
    expect(h.pcs[0].close).toHaveBeenCalled()
    expect(h.ended).toEqual(['logout'])
  })

  it('sends no call frame when there is no call', async () => {
    const h = harness()
    const s = await connected(h)

    h.client.stop()
    expect(s.sent.filter((f) => String(f.type).startsWith('call_'))).toEqual([])
    expect(h.mics).toHaveLength(0)
  })

  it('does not throw when the socket is already gone, and the mic and connection still close', async () => {
    const h = harness()
    const s = await inCall(h)

    // 4001: the session ended on the server; the client stops itself
    s.drop(4001)
    expect(h.ended).toEqual(['closed'])
    expect(h.mics[0].stop).toHaveBeenCalledTimes(1)
    expect(h.pcs[0].close).toHaveBeenCalledTimes(1)
    expect(() => h.client.stop()).not.toThrow()
    expect(h.mics[0].stop).toHaveBeenCalledTimes(1)
  })

  it('offline (socket dropped, retry pending): stop sends nothing, closes mic and connection', async () => {
    const h = harness()
    const s = await inCall(h)

    s.drop(1006)
    expect(h.client.get().online).toBe(false)
    const before = s.sent.length

    expect(() => h.client.stop()).not.toThrow()
    expect(s.sent).toHaveLength(before)
    expect(h.mics[0].stop).toHaveBeenCalledTimes(1)
    expect(h.pcs[0].close).toHaveBeenCalledTimes(1)
    await new Promise((r) => setTimeout(r, 50))
    expect(h.sockets).toHaveLength(1) // no reconnect after stop
  })

  it('stop twice is one leave and one close', async () => {
    const h = harness()
    const s = await inCall(h)

    h.client.stop()
    h.client.stop()
    expect(s.sent.filter((f) => f.type === 'call_leave')).toHaveLength(1)
    expect(h.log.filter((l) => l === 'socket.close')).toHaveLength(1)
    expect(h.mics[0].stop).toHaveBeenCalledTimes(1)
  })

  it('a call being joined (no offer yet) is stopped too: the mic that opens late is closed', async () => {
    const h = harness()
    const s = await connected(h)
    const joining = h.client.calls.join('4')

    await settle()
    h.client.stop()
    await joining
    await settle()
    // nothing is held for the next account
    expect(h.mics.every((m) => m.stop.mock.calls.length > 0)).toBe(true)
    expect(h.client.calls.client.channel).toBeUndefined()
    // the late offer for the dropped join does not open a connection
    const join = s.sent.find((f) => f.type === 'call_join') as { ref: string } | undefined

    if (join)
      s.event({ type: 'call.offer', channel_id: '4', ref: join.ref, session: '11', sdp: 'o' })

    await settle()
    expect(h.pcs.every((p) => p.close.mock.calls.length > 0)).toBe(true)
  })

  it('start after stop runs again, and the next stop leaves the new call', async () => {
    const h = harness()

    await inCall(h)
    h.client.stop()
    const s2 = await inCall(h, '4', '12')

    h.client.stop()
    expect(s2.sent.filter((f) => f.type === 'call_leave')).toEqual([
      { type: 'call_leave', session: '12' },
    ])
    expect(h.mics[1].stop).toHaveBeenCalled()
  })

  it('takes a ringing dm call off the screen on stop', async () => {
    const h = harness()

    h.answers['GET /channels'] = {
      channels: [channel('5', { kind: 'dm', name: null, member_ids: ['1', '2'] })],
    }
    const s = await connected(h)

    h.life.focused = false
    h.life.fire()
    s.event({ type: 'call.updated', channel_id: '5', users: [{ id: '2', muted: false }] })
    await settle()
    expect(h.shown[0]).toMatchObject({ key: 'call:5' })
    h.closed.length = 0
    h.client.stop()
    expect(h.closed).toContain('call:5')
  })
})

// the workspace uid names the storage
describe('a bad workspace uid', () => {
  it.each([
    '../x',
    'A'.repeat(32),
    '',
    'a'.repeat(31),
    'a'.repeat(33),
    'g'.repeat(32),
    'a'.repeat(31) + '\n',
    'a'.repeat(32) + '\n',
    ' ' + 'a'.repeat(32),
  ])('is refused: %j', async (uid) => {
    const h = harness()

    h.answers['GET /me'] = { ...me, workspace: { uid, name: 'Acme' } }
    const writes: string[] = []
    const set = h.mem.set.bind(h.mem)
    const del = h.mem.delete.bind(h.mem)

    h.mem.set = (k, v) => (writes.push('set ' + k), set(k, v))
    h.mem.delete = (k) => (writes.push('del ' + k), del(k))
    await expect(h.client.start()).rejects.toThrow()
    expect(writes).toEqual([])
    expect([...h.mem.keys()]).toEqual([])
    expect(h.sockets).toHaveLength(0)
    expect(h.client.get().me).toBeNull()
    expect(sentOf(h, 'GET', '/channels')).toHaveLength(0)
  })

  it('a missing workspace is refused, not a TypeError on a path', async () => {
    const h = harness()

    h.answers['GET /me'] = { ...me, workspace: undefined }
    await expect(h.client.start()).rejects.toThrow()
    expect([...h.mem.keys()]).toEqual([])
  })

  it('a good uid starts as before', async () => {
    const h = harness()
    const s = await connected(h)

    expect(h.client.get().me?.workspace.uid).toBe(UID)
    expect(h.sockets).toEqual([s])
    expect(h.client.get().online).toBe(true)
    h.client.stop()
  })

  it('a bad uid on login ends in a rejected login with nothing stored', async () => {
    const h = harness()

    h.answers['GET /me'] = { ...me, workspace: { uid: '../x', name: 'Acme' } }
    await expect(h.client.state.loadMe()).rejects.toThrow()
    expect([...h.mem.keys()]).toEqual([])
  })
})

describe('login with a bad workspace uid', () => {
  it('writes nothing to storage and leaves no me', async () => {
    const h = harness()

    h.client.api.token = null
    h.answers['POST /prelogin'] = {
      salt: 'AAAAAAAAAAAAAAAAAAAAAA==',
      kdf: { alg: 'argon2id13', ops: 3, mem: 64 << 20 },
    }
    h.answers['POST /login'] = { token: 'newtok', user: user('1') }
    h.answers['GET /me'] = { ...me, workspace: { uid: '../x', name: 'Acme' } }
    const outcome = await h.client.auth.login('a@b.c', 'pw').then(
      () => 'resolved',
      () => 'rejected',
    )

    expect(h.client.get().me).toBeNull()
    expect([...h.mem.keys()]).toEqual([])
    // the login is rejected; record what happens
    expect(outcome).toBe('rejected')
  })

  it('control: the same login with a good uid resolves', async () => {
    const h = harness()

    h.client.api.token = null
    h.answers['POST /prelogin'] = {
      salt: 'AAAAAAAAAAAAAAAAAAAAAA==',
      kdf: { alg: 'argon2id13', ops: 3, mem: 64 << 20 },
    }
    h.answers['POST /login'] = { token: 'newtok', user: user('1') }
    await h.client.auth.login('a@b.c', 'pw')
    expect(h.client.get().me?.workspace.uid).toBe(UID)
  })
})

// Auth.after rejects without /me, stop survives a failing notify/send
const prelogin = (h: Harness) => {
  h.client.api.token = null
  h.answers['POST /prelogin'] = {
    salt: 'AAAAAAAAAAAAAAAAAAAAAA==',
    kdf: { alg: 'argon2id13', ops: 3, mem: 64 << 20 },
  }
}

describe('after login: /me is required', () => {
  // the user saves the recovery code at once
  const saved = async () => {}
  const flows: [string, (h: Harness) => Promise<unknown>][] = [
    ['login', (h) => h.client.auth.login('a@b.c', 'pw')],
    [
      'setup',
      (h) =>
        h.client.auth.setup(
          {
            workspace_name: 'W',
            email: 'a@b.c',
            display_name: 'A',
            nick: 'a',
            setup_code: 'c',
            password: 'pw',
          },
          saved,
        ),
    ],
    [
      'acceptInvite',
      (h) =>
        h.client.auth.acceptInvite(
          't',
          { email: 'a@b.c', display_name: 'A', nick: 'a', password: 'pw' },
          saved,
        ),
    ],
    ['resetPassword', (h) => h.client.auth.resetPassword('t', 'a@b.c', 'pw', saved)],
  ]

  for (const [name, run] of flows) {
    it(`${name}: bad uid rejects and stores nothing`, async () => {
      const h = harness()

      prelogin(h)
      h.answers['POST /login'] = h.answers['POST /setup'] = { token: 'n', user: user('1') }
      h.answers['POST /invites/t/accept'] = h.answers['POST /reset/t'] = {
        token: 'n',
        user: user('1'),
      }
      h.answers['GET /me'] = { ...me, workspace: { uid: '../x', name: 'Acme' } }
      await expect(run(h)).rejects.toThrow()
      expect([...h.mem.keys()]).toEqual([])
      expect(h.client.get().me).toBeNull()
    })

    it(`${name}: /me 500 rejects`, async () => {
      const h = harness()

      prelogin(h)
      h.answers['POST /login'] = h.answers['POST /setup'] = { token: 'n', user: user('1') }
      h.answers['POST /invites/t/accept'] = h.answers['POST /reset/t'] = {
        token: 'n',
        user: user('1'),
      }
      h.answers['GET /me'] = new Response('{"error":"x"}', { status: 500 })
      await expect(run(h)).rejects.toThrow()
      expect(h.client.get().me).toBeNull()
    })
  }

  it('a rememberKeys failure still resolves the login and me is set', async () => {
    const h = harness()

    prelogin(h)
    h.answers['POST /login'] = { token: 'n', user: user('1') }
    const set = h.mem.set.bind(h.mem)

    // secure storage write for the keys throws
    h.mem.set = (k, v) => {
      if (k.includes('keys')) throw new Error('keychain locked')

      return set(k, v)
    }

    const res = await h.client.auth.login('a@b.c', 'pw')

    expect(res.token).toBe('n')
    expect(h.client.get().me?.workspace.uid).toBe(UID)
  })

  it('after a rejected login the old token is not left as a live session in memory', async () => {
    const h = harness()

    prelogin(h)
    h.answers['POST /login'] = { token: 'newtok', user: user('1') }
    h.answers['GET /me'] = { ...me, workspace: { uid: '../x', name: 'Acme' } }
    await expect(h.client.auth.login('a@b.c', 'pw')).rejects.toThrow()
    expect(h.client.api.token).toBeNull()
  })

  for (const [name, run] of flows) {
    it(`${name}: a rejected login closes the half session on the server with the new token`, async () => {
      const h = harness()

      prelogin(h)
      h.answers['POST /login'] = h.answers['POST /setup'] = { token: 'newtok', user: user('1') }
      h.answers['POST /invites/t/accept'] = h.answers['POST /reset/t'] = {
        token: 'newtok',
        user: user('1'),
      }
      h.answers['GET /me'] = { ...me, workspace: { uid: '../x', name: 'Acme' } }
      await expect(run(h)).rejects.toThrow()
      expect(sentOf(h, 'POST', '/logout')).toHaveLength(1)
      expect(h.client.api.token).toBeNull()
    })
  }

  it('a failing /logout during a rejected login does not hide the original error', async () => {
    const h = harness()

    prelogin(h)
    h.answers['POST /login'] = { token: 'newtok', user: user('1') }
    h.answers['GET /me'] = { ...me, workspace: { uid: '../x', name: 'Acme' } }
    h.answers['POST /logout'] = new Response('{"error":"boom"}', { status: 500 })
    const err = await h.client.auth.login('a@b.c', 'pw').catch((e: Error) => e)

    expect(err).toBeInstanceOf(Error)
    expect(String((err as Error).message)).toMatch(/workspace|uid|invalid/i)
    expect(sentOf(h, 'POST', '/logout')).toHaveLength(1)
    expect(h.client.api.token).toBeNull()
  })

  it('a rejected login without a response token sends no /logout', async () => {
    const h = harness()

    prelogin(h)
    h.answers['POST /login'] = { user: user('1') }
    h.answers['GET /me'] = { ...me, workspace: { uid: '../x', name: 'Acme' } }
    await expect(h.client.auth.login('a@b.c', 'pw')).rejects.toThrow()
    expect(sentOf(h, 'POST', '/logout')).toHaveLength(0)
    expect(h.client.api.token).toBeNull()
  })

  it('a successful login sends no /logout and keeps the token', async () => {
    const h = harness()

    prelogin(h)
    h.answers['POST /login'] = { token: 'n', user: user('1') }
    await h.client.auth.login('a@b.c', 'pw')
    expect(sentOf(h, 'POST', '/logout')).toHaveLength(0)
    expect(h.client.api.token).toBe('n')
  })
})

describe('stop is robust', () => {
  it('every ringing call is closed even when the first notify.close throws', async () => {
    const h = harness()

    h.answers['GET /channels'] = {
      channels: [
        channel('5', { kind: 'dm', name: null, member_ids: ['1', '2'] }),
        channel('6', { kind: 'dm', name: null, member_ids: ['1', '3'] }),
      ],
    }
    const s = await connected(h)

    h.life.focused = false
    h.life.fire()
    s.event({ type: 'call.updated', channel_id: '5', users: [{ id: '2', muted: false }] })
    s.event({ type: 'call.updated', channel_id: '6', users: [{ id: '3', muted: false }] })
    await settle()

    const calls: string[] = []
    const cfg = (
      h.client as never as { config: { platform: { notify: { close: (k: string) => void } } } }
    ).config

    cfg.platform.notify.close = (k) => {
      calls.push(k)

      if (calls.length === 1) throw new Error('notify gone')
    }

    h.client.stop()
    expect(calls).toHaveLength(2)
    expect(s.closed).toBe(true)
  })

  it('a throwing notify.close does not stop socket/state from stopping, and logout still posts /logout', async () => {
    const h = harness()

    h.answers['GET /channels'] = {
      channels: [channel('5', { kind: 'dm', name: null, member_ids: ['1', '2'] })],
    }
    const s = await connected(h)

    h.life.focused = false
    h.life.fire()
    s.event({ type: 'call.updated', channel_id: '5', users: [{ id: '2', muted: false }] })
    await settle()

    ;(
      h.client as never as { config: { platform: { notify: { close: () => void } } } }
    ).config.platform.notify.close = () => {
      throw new Error('notify gone')
    }

    await h.client.logout()
    expect(s.closed).toBe(true)
    expect(sentOf(h, 'POST', '/logout')).toHaveLength(1)
    expect(h.ended).toEqual(['logout'])
    expect(h.client.api.token).toBeNull()
  })

  it('a throwing notify.close still stops socket, state and effects', async () => {
    const h = harness()

    h.answers['GET /channels'] = {
      channels: [channel('5', { kind: 'dm', name: null, member_ids: ['1', '2'] })],
    }
    const s = await connected(h)

    h.life.focused = false
    h.life.fire()
    s.event({ type: 'call.updated', channel_id: '5', users: [{ id: '2', muted: false }] })
    await settle()

    ;(
      h.client as never as { config: { platform: { notify: { close: () => void } } } }
    ).config.platform.notify.close = () => {
      throw new Error('notify gone')
    }

    try {
      h.client.stop()
    } catch {
      // the error may surface; the teardown must not be skipped
    }

    expect(s.closed).toBe(true)
    await new Promise((r) => setTimeout(r, 50))
    expect(h.sockets).toHaveLength(1)
  })

  it('a socket whose send throws still lets the mic and pc close on stop', async () => {
    const h = harness()
    const s = await inCall(h)

    s.send = () => {
      throw new Error('not open')
    }

    expect(() => h.client.stop()).not.toThrow()
    expect(h.mics[0].stop).toHaveBeenCalledTimes(1)
    expect(h.pcs[0].close).toHaveBeenCalledTimes(1)
    expect(s.closed).toBe(true)
  })

  it('stop before start is a no-op and a later start works', async () => {
    const h = harness()

    expect(() => h.client.stop()).not.toThrow()
    // nothing was asked or opened
    expect(h.calls).toEqual([])
    expect(h.sockets).toEqual([])
    const s = await connected(h)

    expect(s.closed).toBe(false)
    h.client.stop()
    expect(s.closed).toBe(true)
  })

  it('start that fails at /me then stop does not throw', async () => {
    const h = harness()

    h.answers['GET /me'] = new Response('{}', { status: 500 })
    await expect(h.client.start()).rejects.toThrow()
    expect(() => h.client.stop()).not.toThrow()
  })
})

// a promise this test releases by hand
function later<T>() {
  let release!: (v: T) => void
  const p = new Promise<T>((r) => (release = r))

  return { p, release }
}

describe('messages that come while something loads', () => {
  it('keeps a message that comes while the channel loads', async () => {
    const h = harness()
    const s = await connected(h)
    const old = message()
    const m2 = message()
    const res = later<unknown>()

    ;(h.client.api as { messages: unknown }).messages = () => res.p
    const open = h.client.state.openChannel('4')

    s.event({ type: 'message.new', rev: 11, message: m2, notify: false })
    res.release({ messages: [old], has_more: false })
    await open
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([old.id, m2.id])
    h.client.stop()
  })

  it('keeps a reply and a root edit that come while the thread loads', async () => {
    const h = harness()
    const s = await connected(h)
    const root = message()
    const r1 = message({ parent_id: root.id })
    const r2 = message({ parent_id: root.id })
    const res = later<unknown>()

    ;(h.client.api as { replies: unknown }).replies = () => res.p
    const open = h.client.state.openThread(root.id, '4')

    s.event({ type: 'message.new', rev: 11, message: r2, notify: false })
    s.event({ type: 'message.updated', rev: 12, message: { ...root, reply_count: 2 } })
    res.release({ root, replies: [r1], has_more: false })
    await open
    const t = h.client.get().threads[root.id]

    expect(t.replies.map((m) => m.id)).toEqual([r1.id, r2.id])
    expect(t.root.reply_count).toBe(2)
    h.client.stop()
  })

  it('keeps a message that comes while the screen loads again', async () => {
    const h = harness()

    h.client.socket.setView('4')
    const s = await connected(h)
    const m1 = message()
    const m2 = message()
    const res = later<unknown>()

    ;(h.client.api as { messages: unknown }).messages = () => res.p
    s.event({ type: 'license.updated' })
    await settle()
    s.event({ type: 'message.new', rev: 11, message: m2, notify: false })
    res.release({ messages: [m1], has_more: false })
    await settle()
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([m1.id, m2.id])
    h.client.stop()
  })
})

describe('a message shows only where it was asked for', () => {
  it('drops messages of another channel or thread from the first page', async () => {
    const h = harness()

    await connected(h)
    const ok = message()

    h.answers['GET /channels/4/messages'] = {
      messages: [message({ channel_id: '5' }), ok, message({ parent_id: ok.id })],
      has_more: false,
    }
    await h.client.state.openChannel('4')
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([ok.id])
    h.client.stop()
  })

  it('drops them from an older page', async () => {
    const h = harness()

    await connected(h)
    const [a, b] = [message(), message()]

    ;(h.client.api as { messages: unknown }).messages = (_: string, o: { before?: string }) =>
      Promise.resolve(
        o.before
          ? {
              messages: [message({ channel_id: '5' }), a, message({ parent_id: b.id })],
              has_more: false,
            }
          : { messages: [b], has_more: true },
      )
    await h.client.state.openChannel('4')
    await h.client.state.loadOlder('4')
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([a.id, b.id])
    h.client.stop()
  })

  it('drops replies of another thread or channel, and a root from elsewhere', async () => {
    const h = harness()
    const s = await connected(h)
    const root = message()
    const ok = message({ parent_id: root.id })

    h.answers[`GET /messages/${root.id}/replies`] = {
      root,
      replies: [message({ parent_id: '1' }), ok, message({ parent_id: root.id, channel_id: '5' })],
      has_more: false,
    }
    await h.client.state.openThread(root.id, '4')
    expect(h.client.get().threads[root.id].replies.map((m) => m.id)).toEqual([ok.id])

    // an event with this thread's root id from another channel goes nowhere here
    s.event({
      type: 'message.new',
      rev: 11,
      message: message({ parent_id: root.id, channel_id: '5' }),
      notify: false,
    })
    s.event({ type: 'message.updated', rev: 12, message: { ...root, channel_id: '5', body: 'x' } })
    expect(h.client.get().threads[root.id].replies.map((m) => m.id)).toEqual([ok.id])
    expect(h.client.get().threads[root.id].root.body).toBe('hi')

    // the thread asked for is in channel 4: a root of channel 5 is not it
    const other = message({ channel_id: '5' })

    h.answers[`GET /messages/${other.id}/replies`] = { root: other, replies: [], has_more: false }
    await expect(h.client.state.openThread(other.id, '4')).rejects.toThrow()
    expect(h.client.get().threads[other.id]).toBeUndefined()
    h.client.stop()
  })

  it('shows no encrypted reply under a root other than the one it signed', async () => {
    const h = harness()
    const s = await connected(h)
    const real = message()
    // the server shows another message of the dm under the real root's id
    const shown = { ...message({ client_id: 'other-root' }), id: real.id }
    const e2e = { v: 6, kid: 'k', nonce: 'n', ct: 'c', kc: 'kc', keys: [], sig: 's' }
    const reply = (root: typeof real) =>
      message({
        parent_id: real.id,
        parent_user_id: root.user_id,
        parent_client_id: root.client_id,
        e2e: e2e as never,
      })
    const mine = reply(shown)

    h.answers[`GET /messages/${real.id}/replies`] = {
      root: shown,
      replies: [reply(real), mine],
      has_more: false,
    }
    await h.client.state.openThread(real.id, '4')
    expect(h.client.get().threads[real.id].replies.map((m) => m.id)).toEqual([mine.id])

    s.event({ type: 'message.new', rev: 11, message: reply(real), notify: false })
    expect(h.client.get().threads[real.id].replies.map((m) => m.id)).toEqual([mine.id])

    // nor does another message sent later under the root's id take its place
    s.event({ type: 'message.updated', rev: 12, message: { ...real, body: 'pay B' } })
    expect(h.client.get().threads[real.id].root.client_id).toBe('other-root')
    s.event({ type: 'message.updated', rev: 13, message: { ...shown, body: 'edited' } })
    expect(h.client.get().threads[real.id].root.body).toBe('edited')
    h.client.stop()
  })

  it('stops paging a thread that does not go on', async () => {
    const h = harness()

    await connected(h)
    const root = message()
    const ok = message({ parent_id: root.id })

    // every page is the same, and says there is more
    h.answers[`GET /messages/${root.id}/replies`] = { root, replies: [ok], has_more: true }
    await h.client.state.openThread(root.id, '4')
    expect(h.client.get().threads[root.id].replies.map((m) => m.id)).toEqual([ok.id])
    h.client.stop()
  })

  it('does not show a thread kept for one channel in another', async () => {
    const h = harness()

    h.answers['GET /channels'] = { channels: [channel('4'), channel('5')] }
    await connected(h)
    const root = message()

    h.answers[`GET /messages/${root.id}/replies`] = { root, replies: [], has_more: false }
    await h.client.state.openThread(root.id, '4')
    // asked again under channel 5: it loads, and the root of channel 4 is not it
    await expect(h.client.state.openThread(root.id, '5')).rejects.toThrow()
    h.client.stop()
  })
})

describe('a channel I am not in any more', () => {
  async function opened(h: Harness) {
    const s = await connected(h)
    const root = message()

    h.answers['GET /channels/4/messages'] = { messages: [root], has_more: false }
    h.answers[`GET /messages/${root.id}/replies`] = { root, replies: [], has_more: false }
    await h.client.state.openChannel('4')
    await h.client.state.openThread(root.id, '4')

    return { s, root }
  }

  it('drops its page and threads when I leave, and loads them again after a rejoin', async () => {
    const h = harness()
    const { root } = await opened(h)

    await h.client.state.leaveChannel('4')
    expect(h.client.get().pages['4']).toBeUndefined()
    expect(h.client.get().threads[root.id]).toBeUndefined()
    h.answers['POST /channels/4/join'] = channel('4')
    await h.client.state.joinChannel('4')
    const before = sentOf(h, 'GET', '/channels/4/messages').length

    await h.client.state.openChannel('4')
    expect(sentOf(h, 'GET', '/channels/4/messages')).toHaveLength(before + 1)
    h.client.stop()
  })

  it('drops them when someone removes me', async () => {
    const h = harness()
    const { s, root } = await opened(h)

    s.event({ type: 'member.left', channel_id: '4', user_id: '1' })
    expect(h.client.get().pages['4']).toBeUndefined()
    expect(h.client.get().threads[root.id]).toBeUndefined()
    h.client.stop()
  })

  it('drops them when the channel list no longer has it', async () => {
    const h = harness()
    const { root } = await opened(h)

    h.answers['GET /channels'] = { channels: [] }
    await h.client.state.loadChannels()
    expect(h.client.get().pages['4']).toBeUndefined()
    expect(h.client.get().threads[root.id]).toBeUndefined()
    h.client.stop()
  })
})

describe('the socket stays honest', () => {
  afterEach(() => void vi.useRealTimers())

  it('drops a socket that hears nothing for a minute, and connects again (n30)', async () => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'],
    })
    const h = harness()

    await h.client.start()
    const s = h.sockets[0]

    s.event({ type: 'hello', user_id: '1' })
    await vi.advanceTimersByTimeAsync(0)
    const probes = () => s.sent.filter((f) => f.type === 'presence_sub').length
    const before = probes()

    // quiet for 30 s: it asks for an answer, and one comes
    await vi.advanceTimersByTimeAsync(30_000)
    expect(probes()).toBe(before + 1)
    s.event({ type: 'presence_list', statuses: {} })
    await vi.advanceTimersByTimeAsync(30_000)
    expect(s.closed).toBe(false)

    // no answer this time
    await vi.advanceTimersByTimeAsync(30_000)
    expect(s.closed).toBe(true)
    expect(h.client.get().online).toBe(false)
    await vi.advanceTimersByTimeAsync(1100)
    expect(h.sockets).toHaveLength(2)
    h.client.stop()
  })

  it('opens one socket when a parked phone comes back to the front (n31)', async () => {
    const h = harness({ foreground: true })
    const s = await connected(h)

    s.drop(4002)
    h.life.activity = { foreground: false }
    h.life.focused = false
    h.life.fire()
    h.life.activity = { foreground: true }
    h.life.focused = true
    h.life.fire()
    expect(h.sockets.filter((x) => !x.closed && x.readyState === 1)).toHaveLength(1)
    h.client.stop()
  })

  it('closes the socket on a hello for another account (n35)', async () => {
    const mismatch = vi.fn()
    const h = harness()
    const client = createClient({
      ...(h.client as unknown as { config: Parameters<typeof createClient>[0] }).config,
      onAccountMismatch: mismatch,
    })

    await client.start()
    const s = h.sockets.at(-1)!

    s.event({ type: 'hello', user_id: '99' })
    expect(mismatch).toHaveBeenCalled()
    expect(s.closed).toBe(true)
    client.stop()
  })
})

describe('requests that fail or answer late', () => {
  it('shows an error to retry when keys changed and the people do not load (n32)', async () => {
    const h = harness()

    await connected(h)
    h.answers['POST /channels/4/messages'] = new Response(
      JSON.stringify({ error: 'keys_changed', message: 'keys changed' }),
      { status: 409 },
    )
    h.answers['GET /users'] = new Response('{}', { status: 500 })
    h.client.state.send('4', null, 'hi')
    await settle()
    expect(h.client.get().pending['c:4'][0].error).toBe('Keys changed')
    h.client.stop()
  })

  it('adds an older page once, and not after the messages were cleared (n34)', async () => {
    const h = harness()

    await connected(h)
    const [a, b, c, d] = [message(), message(), message(), message()]
    let older = later<unknown>()

    ;(h.client.api as { messages: unknown }).messages = (_: string, o: { before?: string }) =>
      o.before ? older.p : Promise.resolve({ messages: [c], has_more: true })
    await h.client.state.openChannel('4')
    const two = Promise.all([h.client.state.loadOlder('4'), h.client.state.loadOlder('4')])

    older.release({ messages: [a, b], has_more: false })
    await two
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([a.id, b.id, c.id])

    // a reset loads the newest again while an older page is on its way
    older = later<unknown>()
    ;(h.client.api as { messages: unknown }).messages = (_: string, o: { before?: string }) =>
      o.before ? older.p : Promise.resolve({ messages: [d], has_more: true })
    const late = h.client.state.loadOlder('4')

    h.client.state.clearMessages()
    await h.client.state.openChannel('4')
    older.release({ messages: [b], has_more: true })
    await late
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([d.id])
    h.client.stop()
  })

  it('sends a thread read again after it failed (n36)', async () => {
    const h = harness()

    await connected(h)
    h.answers['POST /threads/7/read'] = new Response('{}', { status: 500 })
    h.client.state.markThreadRead('7', '9')
    await settle()
    delete h.answers['POST /threads/7/read']
    h.client.state.markThreadRead('7', '9')
    await settle()
    expect(sentOf(h, 'POST', '/threads/7/read')).toHaveLength(2)
    h.client.stop()
  })

  it('an edit answer does not undo a reaction that came while it ran (n39)', async () => {
    const h = harness()
    const s = await connected(h)
    const m = message({ user_id: '1' })

    h.answers['GET /channels/4/messages'] = { messages: [m], has_more: false }
    await h.client.state.openChannel('4')
    const res = later<Message>()

    ;(h.client.api as { edit: unknown }).edit = () => res.p
    const edit = h.client.state.editMessage(m, 'new')

    await tick() // the request is out
    const edited = { ...m, body: 'new', edited_at: '2026-11-05T10:01:00Z' }

    s.event({ type: 'message.updated', rev: 11, message: edited })
    s.event({
      type: 'message.updated',
      rev: 12,
      message: { ...edited, reactions: [{ emoji: '👍', user_ids: ['2'] }] },
    })
    res.release(edited)
    await edit
    expect(h.client.get().pages['4'].list[0].reactions).toHaveLength(1)
    h.client.stop()
  })

  it('stop drops the keys and timers of encryption (n41)', async () => {
    const h = harness()

    await connected(h)
    const stop = vi.spyOn(h.client.e2e, 'stop')

    h.client.stop()
    expect(stop).toHaveBeenCalled()
  })
})

describe('accounts on this device', () => {
  const kv = () => {
    const m = new Map<string, string>()

    return {
      m,
      get: async (k: string) => m.get(k) ?? null,
      set: async (k: string, v: string) => void m.set(k, v),
      remove: async (k: string) => void m.delete(k),
    }
  }
  const a = {
    server: 'https://a.io',
    token: 't',
    userId: '1',
    workspaceUid: UID,
    workspaceName: 'A',
    email: 'a@a.io',
    displayName: 'A',
  }

  it('keeps both of two changes at once, and starts again from a broken entry (n37)', async () => {
    const store = kv()
    const list = accounts(store)

    await list.add(a)
    await Promise.all([list.signOut(a), list.add({ ...a, userId: '2' })])
    const all = await list.list()

    expect(all.map((x) => [x.userId, x.token])).toEqual([
      ['1', null],
      ['2', 't'],
    ])

    store.m.set('budgie.accounts', '{broken')
    expect(await list.list()).toEqual([])
    await list.add(a)
    expect(await list.list()).toHaveLength(1)
  })
})

describe('cursors and pages stay put', () => {
  it('keeps the read cursor when a read event for an older message comes late', async () => {
    const h = harness()

    h.answers['GET /channels'] = { channels: [channel('4', { last_seq: 9, last_read_seq: 7 })] }
    const s = await connected(h)
    const read = () => h.client.get().channels['4'].last_read_seq

    s.event({ type: 'read', channel_id: '4', last_read_seq: 5 })
    expect(read()).toBe(7)
    s.event({ type: 'read', channel_id: '4', last_read_seq: 8 })
    expect(read()).toBe(8)
    h.client.stop()
  })

  it('keeps last_seq when an old message is edited', async () => {
    const h = harness()

    h.answers['GET /channels'] = { channels: [channel('4', { last_seq: 9, last_read_seq: 9 })] }
    const s = await connected(h)

    s.event({ type: 'message.updated', rev: 11, message: message({ seq: 3, body: 'edited' }) })
    expect(h.client.get().channels['4'].last_seq).toBe(9)
    h.client.stop()
  })

  it('shows a message I deleted as deleted, without waiting for an event', async () => {
    const h = harness()
    const m = message({ user_id: '1', reactions: [{ emoji: '👍', user_ids: ['2'] }] })

    h.answers['GET /channels/4/messages'] = { messages: [m], has_more: false }
    await connected(h)
    await h.client.state.openChannel('4')
    await h.client.state.deleteMessage(m)
    expect(sentOf(h, 'DELETE', `/messages/${m.id}`)).toHaveLength(1)
    expect(h.client.get().pages['4'].list).toEqual([
      { ...m, deleted: true, body: '', reactions: [], files: [], e2e: null },
    ])
    h.client.stop()
  })

  it('posts no read when everything is read already', async () => {
    const h = harness()

    h.answers['GET /channels'] = { channels: [channel('4', { last_seq: 5, last_read_seq: 5 })] }
    await connected(h)
    h.client.state.markRead('4')
    await settle()
    expect(sentOf(h, 'POST', '/channels/4/read')).toEqual([])
    h.client.stop()
  })

  it('keeps 50 messages of a channel in the back, and more of the one on screen', async () => {
    for (const onScreen of [false, true]) {
      const h = harness()

      if (onScreen) h.client.socket.setView('4')

      const s = await connected(h)

      await h.client.state.openChannel('4')

      for (let i = 0; i < 60; i++) {
        s.event({ type: 'message.new', rev: 11 + i, message: message(), notify: false })
      }

      expect(h.client.get().pages['4'].list).toHaveLength(onScreen ? 60 : 50)
      h.client.stop()
    }
  })
})

describe('what a message lets me do', () => {
  it('edits only my own messages', async () => {
    const h = harness()

    await connected(h)
    expect(h.client.state.canEdit(message({ user_id: '1' }))).toBe(true)
    expect(h.client.state.canEdit(message({ user_id: '2' }))).toBe(false)
    h.client.stop()
  })

  it('replies to a root that is there, not to a deleted one', async () => {
    const h = harness()

    await connected(h)
    expect(h.client.state.canReply(message())).toBe(true)
    expect(h.client.state.canReply(message({ deleted: true, body: '' }))).toBe(false)
    h.client.stop()
  })

  it('searches only channels it knows and no encrypted dm', async () => {
    const h = harness()

    await connected(h)
    h.client.state.putChannel(
      channel('9', { kind: 'dm', name: null, encrypted: true, member_ids: ['1', '2'] }),
    )
    expect(h.client.state.searchable(message())).toBe(true)
    // plain text the server gives for an encrypted dm, or for a channel it never listed
    expect(h.client.state.searchable(message({ channel_id: '9' }))).toBe(false)
    expect(h.client.state.searchable(message({ channel_id: '404' }))).toBe(false)
    h.client.stop()
  })

  it('shows plain text in a dm as an old format, takes no edit of it, and keeps the dm', async () => {
    const h = harness()

    await connected(h)
    h.client.state.putChannel(channel('9', { kind: 'dm', name: null, member_ids: ['1', '2'] }))
    await settle()
    const plain = message({ channel_id: '9', user_id: '1' })

    expect(h.client.e2e.plainOf(plain)).toBe('old_format')
    // a row that did not open takes no edit, reaction or reply
    expect(h.client.state.canEdit(plain)).toBe(false)
    expect(h.client.state.canReact(plain)).toBe(false)
    expect(h.client.state.canReply(plain)).toBe(false)
    expect(h.client.state.canEdit(message({ user_id: '1' }))).toBe(true)
    // the server drops it from the list, or shows it as a channel: still a dm here
    h.client.state.leftChannel('9')
    expect(h.client.e2e.plainOf(plain)).toBe('old_format')
    h.client.state.putChannel(channel('9', { kind: 'public', name: 'x' }))
    expect(h.client.e2e.plainOf(plain)).toBe('old_format')
    expect(h.client.e2e.blocked(h.client.get().channels['9'])).toBeTruthy()
    expect(h.client.state.searchable(plain)).toBe(false)
    h.client.stop()
  })

  it('a public channel previewed from Browse is plain', async () => {
    const h = harness()

    await connected(h)
    // not in my list, and never a dm here
    expect(h.client.e2e.plainOf(message({ channel_id: '404', body: 'hi' }))).toEqual({
      body: 'hi',
    })
    h.client.stop()
  })
})

describe('a send the server turns away', () => {
  it('reads the people again once on keys_changed, then keeps the error', async () => {
    const h = harness()

    await connected(h)
    let posts = 0

    // the server gives up after 10, so a client that keeps asking stops too
    h.answers['POST /channels/4/messages'] = () =>
      ++posts > 10
        ? new Response('{}', { status: 500 })
        : new Response(JSON.stringify({ error: 'keys_changed', message: 'keys changed' }), {
            status: 409,
          })
    const usersBefore = sentOf(h, 'GET', '/users').length

    h.client.state.send('4', null, 'hi')
    await settle()
    await settle()
    expect(sentOf(h, 'POST', '/channels/4/messages')).toHaveLength(2)
    expect(sentOf(h, 'GET', '/users')).toHaveLength(usersBefore + 1)
    // no loop: it says so and waits for a retry
    expect(h.client.get().pending['c:4'][0].error).toMatch(/^Could not send/)
    h.client.stop()
  })
})

describe('the socket after a drop', () => {
  it('loads the pages again after a sync reset, without what the server no longer has', async () => {
    const h = harness()
    const gone = message()
    const kept = message()

    h.answers['GET /channels/4/messages'] = { messages: [gone, kept], has_more: false }
    h.client.socket.setView('4')
    const s = await connected(h)

    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([gone.id, kept.id])
    h.answers['GET /sync'] = { reset: true, rev: 50 }
    h.answers['GET /channels/4/messages'] = { messages: [kept], has_more: false }
    s.drop(1006)
    h.client.socket.wake()
    await settle()
    h.sockets.at(-1)!.event({ type: 'hello', user_id: '1' })
    await settle()
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([kept.id])
    h.client.stop()
  })

  it('takes no event from a socket that was dropped', async () => {
    const h = harness()

    h.client.socket.setView('4')
    const old = await connected(h)

    old.drop(1006)
    h.client.socket.wake()
    await settle()
    const now = h.sockets.at(-1)!

    now.event({ type: 'hello', user_id: '1' })
    await settle()
    old.event({ type: 'message.new', rev: 60, message: message(), notify: false })
    old.event({ type: 'presence', user_id: '2', status: 'online' })
    expect(h.client.get().pages['4'].list).toEqual([])
    expect(h.client.get().presence).toEqual({})
    const fresh = message()

    now.event({ type: 'message.new', rev: 61, message: fresh, notify: false })
    expect(h.client.get().pages['4'].list.map((m) => m.id)).toEqual([fresh.id])
    h.client.stop()
  })

  it('sends no frame until the sync after hello is done', async () => {
    const h = harness()

    await h.client.start()
    const s = h.sockets[0]
    let release = (_: unknown) => {}

    ;(h.client.api as { sync: unknown }).sync = async () => {
      await new Promise((r) => (release = r))

      return { reset: true, rev: 10 }
    }

    // the socket is open, but nothing is synced yet
    h.client.socket.setView('4')
    s.event({ type: 'hello', user_id: '1' })
    await tick()
    h.client.socket.setView('4')
    h.client.socket.watch(['2'])
    expect(s.sent).toEqual([])
    release(null)
    await settle()
    expect(s.sent.filter((f) => f.type === 'view')).toEqual([{ type: 'view', channel_id: '4' }])
    h.client.stop()
  })
})
