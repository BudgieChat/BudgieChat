import type { Message } from './types'
import { sameDay } from './format'

// A message list as it is drawn: day labels, the New line, the lines of calls and of
// security codes that changed, and messages that join the card above them (top) or
// below them (bottom).
export type Row<P> =
  | { kind: 'day'; key: string; at: string }
  | { kind: 'new'; key: string }
  | { kind: 'code'; key: string; user_id: string }
  | { kind: 'call'; key: string; m: Message; last: boolean }
  | { kind: 'msg'; key: string; m: Message; top: boolean; bottom: boolean }
  | { kind: 'pending'; key: string; p: P; top: boolean; bottom: boolean }

// one card while the same person keeps writing, up to 5 minutes between messages
export const JOIN_MS = 5 * 60 * 1000

export function rows<P extends { client_id: string }>(
  list: Message[],
  unsent: P[],
  me: string,
  firstNewId = '',
  now = Date.now(),
  codes: { user_id: string; at: number }[] = [], // security codes that changed, see E2e.changesIn
): Row<P>[] {
  const out: Row<P>[] = []
  let last: { user: string; at: number; row: { bottom: boolean } } | null = null
  const lastLine = list.filter((m) => m.call).at(-1)
  // a change before the first message loaded shows once older ones load
  const first = list.length ? Date.parse(list[0].created_at) : 0
  const lines = codes.filter((c) => c.at >= first).sort((a, b) => a.at - b.at)
  const linesUpTo = (at: number) => {
    while (lines.length && lines[0].at <= at) {
      const c = lines.shift()!

      out.push({ kind: 'code', key: `code-${c.user_id}-${c.at}`, user_id: c.user_id })
      last = null
    }
  }

  for (const [i, m] of list.entries()) {
    const prev = list[i - 1]

    linesUpTo(Date.parse(m.created_at) - 1)

    if (!prev || !sameDay(prev.created_at, m.created_at)) {
      out.push({ kind: 'day', key: 'day-' + m.id, at: m.created_at })
      last = null
    }

    if (m.id === firstNewId) {
      out.push({ kind: 'new', key: 'new' })
      last = null
    }

    // it holds no text, so it says nothing about the dm being encrypted
    if (m.call) {
      out.push({ kind: 'call', key: m.id, m, last: m === lastLine })
      last = null
      continue
    }

    const at = Date.parse(m.created_at)
    const row = { kind: 'msg' as const, key: m.id, m, top: false, bottom: false }

    if (last && last.user === m.user_id && at - last.at < JOIN_MS) {
      row.top = true
      last.row.bottom = true
    }

    out.push(row)
    last = { user: m.user_id, at, row }
  }

  linesUpTo(Infinity)

  // my unsent messages join my last card, and each other
  for (const p of unsent) {
    const row = { kind: 'pending' as const, key: p.client_id, p, top: false, bottom: false }

    if (last && last.user === me && now - last.at < JOIN_MS) {
      row.top = true
      last.row.bottom = true
    }

    out.push(row)
    last = { user: me, at: now, row }
  }

  return out
}
