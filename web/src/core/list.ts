// Pure helpers that keep message lists in order. Events and sync pages come in
// rev order, not message order, so a message is always put in its place.
import type { Message } from './types'

// Page is the newest loaded window of a channel's top level messages, oldest first.
// live: loaded while I was a member, so events keep it current.
export interface Page {
  list: Message[]
  hasMore: boolean // older messages exist
  live: boolean
}

// belongs: m is in the channel and thread asked for. A signature checks the
// message's own place, so one the server puts in another dm or thread would open.
export const belongs = (m: Message, channelId: string, parentId: string | null) =>
  m.channel_id === channelId && m.parent_id === parentId

// underRoot: an encrypted reply signed the root on screen, not only its server id.
// A server showing another message as the root gets none of its replies.
export const underRoot = (root: Message, m: Message) =>
  !m.e2e || (m.parent_user_id === root.user_id && m.parent_client_id === root.client_id)

// sameRoot: a new text of the root on screen, not another message under its id. Its replies
// were checked against the first one.
export const sameRoot = (a: Message, b: Message) =>
  a.user_id === b.user_id && a.client_id === b.client_id

// Thread is a root and all its replies, oldest first.
export interface Thread {
  root: Message
  replies: Message[]
  live: boolean
}

// cmpId orders numeric id strings without turning them into numbers.
export function cmpId(a: string, b: string): number {
  return a.length - b.length || (a < b ? -1 : a > b ? 1 : 0)
}

// Hermes may not have toSpliced, with and findLastIndex.
function lastIndex<T>(list: T[], f: (x: T) => boolean): number {
  for (let i = list.length - 1; i >= 0; i--) if (f(list[i])) return i

  return -1
}

function replaced<T>(list: T[], i: number, x: T): T[] {
  const out = list.slice()

  out[i] = x

  return out
}

function inserted<T>(list: T[], i: number, x: T): T[] {
  const out = list.slice()

  out.splice(i, 0, x)

  return out
}

export function upsertTop(page: Page, m: Message): Page {
  const i = page.list.findIndex((x) => x.id === m.id)

  if (i >= 0) return { ...page, list: replaced(page.list, i, m) }

  const first = page.list[0]

  // older than the window: "load older" brings it
  if (page.hasMore && first && m.seq! < first.seq!) return page

  const at = lastIndex(page.list, (x) => x.seq! < m.seq!) + 1

  return { ...page, list: inserted(page.list, at, m) }
}

// trimPage keeps the newest max messages; "load older" brings the rest back
export function trimPage(page: Page, max: number): Page {
  if (page.list.length <= max) return page

  return { ...page, list: page.list.slice(-max), hasMore: true }
}

export function upsertReply(thread: Thread, m: Message): Thread {
  const i = thread.replies.findIndex((x) => x.id === m.id)

  if (i >= 0) return { ...thread, replies: replaced(thread.replies, i, m) }

  const at = lastIndex(thread.replies, (x) => cmpId(x.id, m.id) < 0) + 1

  return { ...thread, replies: inserted(thread.replies, at, m) }
}
