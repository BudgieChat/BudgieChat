import { expect, test } from 'vitest'
import type { Message } from '../../src/core/types'
import { cmpId, trimPage, upsertReply, upsertTop } from '../../src/core/list'

const msg = (id: string, seq: number | null, body = ''): Message => ({
  id,
  seq,
  body,
  channel_id: '1',
  user_id: '1',
  parent_id: seq === null ? '1' : null,
  client_id: '',
  edited_at: null,
  deleted: false,
  created_at: '',
  reply_count: 0,
  last_reply_at: null,
  reactions: [],
  files: [],
  e2e: null,
})

const ids = (list: Message[]) => list.map((m) => m.id)

test('cmpId compares as numbers', () => {
  expect(cmpId('9', '10')).toBeLessThan(0)
  expect(cmpId('10', '9')).toBeGreaterThan(0)
  expect(cmpId('12', '12')).toBe(0)
  expect(cmpId('123456789012345678', '123456789012345679')).toBeLessThan(0)
})

test('cmpId orders 18 and 19 digit ids', () => {
  expect(cmpId('999999999999999999', '1000000000000000000')).toBeLessThan(0)
  expect(cmpId('1000000000000000000', '999999999999999999')).toBeGreaterThan(0)
  expect(cmpId('9223372036854775806', '9223372036854775807')).toBeLessThan(0)
  expect(cmpId('9007199254740993', '9007199254740992')).toBeGreaterThan(0)
  expect(cmpId('9223372036854775807', '9223372036854775807')).toBe(0)
})

test('upsertTop puts messages in seq order', () => {
  let page = { list: [msg('10', 1)], hasMore: false, live: true }

  page = upsertTop(page, msg('30', 3))
  page = upsertTop(page, msg('20', 2)) // came late
  expect(ids(page.list)).toEqual(['10', '20', '30'])

  page = upsertTop(page, msg('20', 2, 'edited'))
  expect(ids(page.list)).toEqual(['10', '20', '30'])
  expect(page.list[1].body).toBe('edited')
})

test('upsertTop skips messages older than a partial window', () => {
  const page = { list: [msg('50', 5)], hasMore: true, live: true }

  expect(upsertTop(page, msg('40', 4))).toBe(page)
  expect(ids(upsertTop({ ...page, hasMore: false }, msg('40', 4)).list)).toEqual(['40', '50'])
})

test('trimPage keeps the newest messages', () => {
  const page = { list: [msg('10', 1), msg('20', 2), msg('30', 3)], hasMore: false, live: true }

  expect(trimPage(page, 3)).toBe(page)
  const cut = trimPage(page, 2)

  expect(ids(cut.list)).toEqual(['20', '30'])
  expect(cut.hasMore).toBe(true)
})

test('upsertReply orders by id', () => {
  const root = msg('1', 1)
  let t = { root, replies: [msg('5', null)], live: true }

  t = upsertReply(t, msg('12', null))
  t = upsertReply(t, msg('9', null))
  expect(ids(t.replies)).toEqual(['5', '9', '12'])

  t = upsertReply(t, msg('9', null, 'edited'))
  expect(ids(t.replies)).toEqual(['5', '9', '12'])
  expect(t.replies[1].body).toBe('edited')
})
