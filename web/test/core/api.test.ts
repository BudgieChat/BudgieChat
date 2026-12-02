import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { Api, ApiError } from '../../src/core/api'

// ids that go into a path are encoded
const urls: string[] = []
const api = new Api({
  server: 'https://s.io',
  token: 't',
  device: { platform: 'web', name: 'test' },
  fetch: (async (url: string) => {
    urls.push(url)

    return {
      ok: true,
      status: 204,
      headers: { get: () => null },
      json: async () => ({}),
      arrayBuffer: async () => new ArrayBuffer(0),
    }
  }) as never,
  form: () => null,
})

const BAD = '42?x/../y#z'
const ENC = '42%3Fx%2F..%2Fy%23z'

// every method that takes an id, called with a hostile one
const calls: [string, () => unknown][] = [
  ['deleteInvite', () => api.deleteInvite(BAD)],
  ['lockKey', () => api.lockKey(BAD, 'a', 'b')],
  ['userKeys', () => api.userKeys(BAD)],
  ['resetLink', () => api.resetLink(BAD)],
  ['deactivate', () => api.deactivate(BAD)],
  ['join', () => api.join(BAD)],
  ['leave', () => api.leave(BAD)],
  ['members', () => api.members(BAD)],
  ['addMember', () => api.addMember(BAD, '1')],
  ['removeMember id', () => api.removeMember(BAD, '1')],
  ['removeMember user', () => api.removeMember('1', BAD)],
  ['readChannel', () => api.readChannel(BAD, 1)],
  ['readThread', () => api.readThread(BAD, '1')],
  ['prefs', () => api.prefs(BAD, {})],
  ['sendMessage', () => api.sendMessage(BAD, { body: 'x', client_id: 'c' })],
  ['messages', () => api.messages(BAD)],
  ['message', () => api.message(BAD)],
  ['replies', () => api.replies(BAD)],
  ['edit', () => api.edit(BAD, { body: 'x' })],
  ['deleteMessage', () => api.deleteMessage(BAD)],
  ['react', () => api.react(BAD, 'x')],
  ['unreact', () => api.unreact(BAD, 'x')],
  ['reminderDone', () => api.reminderDone(BAD)],
  ['deleteReminder', () => api.deleteReminder(BAD)],
  ['askKeys', () => api.askKeys(BAD, 'k')],
  ['missingKeys', () => api.missingKeys(BAD, { user_id: '1', kid: 'k' })],
  ['giveKeys', () => api.giveKeys(BAD, { user_id: '1', kid: 'k', keys: [] })],
  ['endKeyRequest id', () => api.endKeyRequest(BAD, '1')],
  ['endKeyRequest user', () => api.endKeyRequest('1', BAD)],
  ['fileBytes', () => api.fileBytes(BAD)],
]

describe('api paths', () => {
  it('fileURL encodes the id and leaves numbers alone', () => {
    expect(api.fileURL('42')).toBe('https://s.io/api/files/42')
    expect(api.fileURL('42?x')).toBe('https://s.io/api/files/42%3Fx')
    expect(api.fileURL('42?/../x')).toBe('https://s.io/api/files/42%3F%2F..%2Fx')
    expect(api.fileRequest('42?x').uri).toBe('https://s.io/api/files/42%3Fx')
  })

  it.each(calls)('%s: the id cannot add a segment or a query', async (_, f) => {
    urls.length = 0
    await f()
    expect(urls).toHaveLength(1)
    const path = urls[0].replace('https://s.io/api', '')

    expect(path).toContain(ENC)
    // the only "?" can be the query the method adds itself, after the id
    const q = path.indexOf('?')

    expect(q === -1 || q > path.indexOf(ENC)).toBe(true)
    expect(path).not.toContain('/../')
    expect(path).not.toContain('#')
  })

  it('numeric ids make the same urls as before', async () => {
    urls.length = 0
    await api.message('12')
    await api.deleteMessage('12')
    await api.join('5')
    await api.removeMember('5', '7')
    await api.react('12', '+1')
    expect(urls.map((u) => u.replace('https://s.io/api', ''))).toEqual([
      '/messages/12',
      '/messages/12',
      '/channels/5/join',
      '/channels/5/members/7',
      '/messages/12/reactions/%2B1',
    ])
  })

  it('no path in api.ts takes a value without encoding it', () => {
    const src = readFileSync(new URL('../../src/core/api.ts', import.meta.url), 'utf8')
    const raw = [
      ...src.matchAll(/`[^`]*\$\{(?!enc\(|this\.server|query\(|this\.token|k\})[^}]*\}[^`]*`/g),
    ].map((m) => m[0])

    expect(raw).toEqual([])
  })
})

// n33: a captive portal answers 200 with a page of its own
it('turns a 200 that is not json into an ApiError', async () => {
  const portal = new Api({
    server: 'https://s.io',
    token: 't',
    device: { platform: 'web', name: 'test' },
    fetch: (async () => new Response('<html>log in to the wifi</html>', { status: 200 })) as never,
    form: () => null,
  })

  await expect(portal.channels()).rejects.toBeInstanceOf(ApiError)
})

// a double click sends one request, not two
describe('identical requests in flight', () => {
  function counting(answer: () => Promise<unknown>) {
    const sent: { url: string; init: { method: string; body?: unknown } }[] = []
    const api = new Api({
      server: 'https://s.io',
      token: 't',
      device: { platform: 'web', name: 'test' },
      fetch: (async (url: string, init: never) => {
        sent.push({ url, init })

        return answer()
      }) as never,
      form: () => ({}),
    })

    return { api, sent }
  }

  const ok = async () => new Response('{"id":"c1"}', { status: 200 })

  it('two identical POSTs at once make one fetch and get the same answer', async () => {
    const { api, sent } = counting(ok)
    const [a, b] = await Promise.all([api.createChannel('x'), api.createChannel('x')])

    expect(sent).toHaveLength(1)
    expect(a).toEqual({ id: 'c1' })
    expect(b).toBe(a)
  })

  it('a failed one rejects both, and a retry afterwards is a new request', async () => {
    let fail = true
    const { api, sent } = counting(async () =>
      fail
        ? new Response('{"error":"invalid","message":"invite invalid"}', { status: 400 })
        : new Response('{"id":"c1"}', { status: 200 }),
    )
    const both = [api.createChannel('x'), api.createChannel('x')]

    for (const p of both) await expect(p).rejects.toBeInstanceOf(ApiError)

    expect(sent).toHaveLength(1)

    fail = false
    await expect(api.createChannel('x')).resolves.toEqual({ id: 'c1' })
    expect(sent).toHaveLength(2)
  })

  it('different bodies make two fetches', async () => {
    const { api, sent } = counting(ok)

    await Promise.all([api.createChannel('x'), api.createChannel('y')])
    expect(sent).toHaveLength(2)
  })

  it('two identical GETs make two fetches', async () => {
    const { api, sent } = counting(async () => new Response('{"channels":[]}', { status: 200 }))

    await Promise.all([api.channels(), api.channels()])
    expect(sent).toHaveLength(2)
  })

  it('a multipart upload twice makes two fetches', async () => {
    const { api, sent } = counting(ok)
    const file = { name: 'a.png', mime: 'image/png', data: 'x' }

    await Promise.all([api.uploadFile(file), api.uploadFile(file)])
    expect(sent).toHaveLength(2)
  })
})
