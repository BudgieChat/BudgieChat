import type { Message } from './types'
import { sameDay } from './format'

// A message list as it is drawn: day labels, the New line, the lines where a dm
// turned encrypted or plain, the lines of calls, and messages that join the card above
// them (top) or below them (bottom).
export type Row<P> =
  | { kind: 'day'; key: string; at: string }
  | { kind: 'new'; key: string }
  | { kind: 'encrypted'; key: string }
  | { kind: 'plain'; key: string }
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
): Row<P>[] {
  const out: Row<P>[] = []
  let last: { user: string; at: number; row: { bottom: boolean } } | null = null
  let wasSealed: boolean | null = null // of the last message not deleted
  const lastLine = list.filter((m) => m.call).at(-1)

  for (const [i, m] of list.entries()) {
    const prev = list[i - 1]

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

    const sealed = !!m.e2e

    if (!m.deleted) {
      if (wasSealed !== null && sealed !== wasSealed) {
        out.push({ kind: sealed ? 'encrypted' : 'plain', key: 'enc-' + m.id })
        last = null
      }

      wasSealed = sealed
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
