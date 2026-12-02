import { expect, test } from 'vitest'
import type { Message } from '../../src/core/types'
import { rows } from '../../src/core/rows'

const msg = (id: string, user: string, at: string): Message => ({
  id,
  seq: Number(id),
  body: '',
  channel_id: '1',
  user_id: user,
  parent_id: null,
  client_id: '',
  edited_at: null,
  deleted: false,
  created_at: at,
  reply_count: 0,
  last_reply_at: null,
  reactions: [],
  files: [],
  e2e: null,
})

// k: kind, t/b: joins the card above/below
const shape = (r: ReturnType<typeof rows>) =>
  r.map((x) =>
    x.kind === 'msg' || x.kind === 'pending'
      ? `${x.key}${x.top ? 't' : ''}${x.bottom ? 'b' : ''}`
      : x.kind,
  )

test('messages in a row from one person share a card', () => {
  const list = [
    msg('1', 'a', '2026-10-18T09:12:00'),
    msg('2', 'a', '2026-10-18T09:13:00'),
    msg('3', 'a', '2026-10-18T09:14:00'),
    msg('4', 'b', '2026-10-18T09:14:30'), // someone else
    msg('5', 'a', '2026-10-18T09:15:00'),
    msg('6', 'a', '2026-10-18T09:33:00'), // more than 5 minutes
    msg('7', 'a', '2026-10-18T09:34:00'),
    msg('8', 'a', '2026-10-18T09:35:00'), // after the New line
    msg('9', 'a', '2026-10-19T00:01:00'), // next day
  ]

  expect(shape(rows(list, [], 'a', '8'))).toEqual([
    'day',
    '1b',
    '2tb',
    '3t',
    '4',
    '5',
    '6b',
    '7t',
    'new',
    '8',
    'day',
    '9',
  ])
})

test('unsent messages join my last card', () => {
  const list = [msg('1', 'me', '2026-10-18T10:41:00')]
  const unsent = [{ client_id: 'x' }, { client_id: 'y' }]
  const now = Date.parse('2026-10-18T10:42:00')

  expect(shape(rows(list, unsent, 'me', '', now))).toEqual(['day', '1b', 'xtb', 'yt'])
  expect(shape(rows(list, unsent, 'other', '', now))).toEqual(['day', '1', 'xb', 'yt'])
})

test('a line where the dm turned encrypted', () => {
  const plain = msg('1', 'a', '2026-10-14T10:00:00Z')
  const sealed = { ...msg('2', 'a', '2026-10-14T10:01:00Z'), e2e: {} as Message['e2e'] }

  expect(rows([plain, sealed], [], 'a').map((r) => r.kind)).toEqual([
    'day',
    'msg',
    'encrypted',
    'msg',
  ])
  // from the start, nothing to mark
  expect(rows([sealed], [], 'a').map((r) => r.kind)).toEqual(['day', 'msg'])
})

test('lines where a dm goes plain and back, across a deleted message', () => {
  const at = (n: number) => `2026-10-14T10:0${n}:00Z`
  const first = { ...msg('1', 'a', at(1)), e2e: {} as Message['e2e'] }
  const gone = { ...msg('2', 'a', at(2)), deleted: true }
  const plain = msg('3', 'a', at(3))
  const sealed = { ...msg('4', 'a', at(4)), e2e: {} as Message['e2e'] }
  const kinds = rows([first, gone, plain, sealed], [], 'a').map((r) => r.kind)

  expect(kinds).toEqual(['day', 'msg', 'msg', 'plain', 'msg', 'encrypted', 'msg'])
})

test('a call line splits the cards and says nothing about encryption', () => {
  const line = (id: string, at: string, event: 'started' | 'ended') => ({
    ...msg(id, 'a', at),
    call: { event, by: 'a' },
  })
  const sealed = (id: string, at: string) => ({
    ...msg(id, 'a', at),
    e2e: {} as Message['e2e'],
  })
  const list = [
    sealed('1', '2026-10-14T10:00:00Z'),
    line('2', '2026-10-14T10:01:00Z', 'started'),
    sealed('3', '2026-10-14T10:02:00Z'),
    line('4', '2026-10-14T10:03:00Z', 'ended'),
  ]
  const out = rows(list, [], 'a')

  expect(shape(out)).toEqual(['day', '1', 'call', '3', 'call'])
  // only the newest line has something to act on
  expect(out.flatMap((r) => (r.kind === 'call' ? [r.last] : []))).toEqual([false, true])
})
