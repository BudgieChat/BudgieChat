// What any screen works out from the state, the same on every client.
import type { AppState } from './state'
import type { Channel, Message, User } from './types'
import { type MentionRow, mentionRows } from './text'

type S = Pick<AppState, 'me' | 'users' | 'channels' | 'pages' | 'threads' | 'members' | 'view'> &
  Partial<Pick<AppState, 'e2e'>>

export function nameOf(s: Pick<S, 'users'>, id: string): string {
  return s.users[id]?.display_name ?? 'Unknown'
}

// people to pick: budgie is not one
export function activeUsers(s: Pick<S, 'users'>): User[] {
  return Object.values(s.users)
    .filter((u) => !u.deactivated && !u.bot)
    .sort((a, b) => a.display_name.localeCompare(b.display_name))
}

// memberIds of a dm this device keeps members for is that set, never the server's list
export function memberIds(s: Pick<S, 'e2e'>, ch: Channel): string[] {
  return s.e2e?.dms[ch.id] ?? ch.member_ids ?? []
}

const keptDm = (s: Pick<S, 'e2e'>, ch: Channel) => !!s.e2e && Object.hasOwn(s.e2e.dms, ch.id)

// the other people of a dm
export function others(s: Pick<S, 'me' | 'e2e'>, ch: Channel): string[] {
  return memberIds(s, ch).filter((id) => id !== s.me?.id)
}

// channelTitle is "#name" for channels and the other people's names, by name, for dms.
export function channelTitle(s: Pick<S, 'me' | 'users' | 'e2e'>, ch: Channel): string {
  if (ch.kind !== 'dm' && !keptDm(s, ch)) return '#' + ch.name

  const rest = others(s, ch)

  if (rest.length === 0) return nameOf(s, s.me!.id) + ' (you)'

  return rest
    .map((id) => nameOf(s, id))
    .sort((a, b) => a.localeCompare(b))
    .join(', ')
}

// group dms show first names, so more of them fit
export function channelLabel(s: Pick<S, 'me' | 'users' | 'e2e'>, ch: Channel): string {
  if (ch.kind !== 'dm' && !keptDm(s, ch)) return ch.name!

  const people = others(s, ch)

  if (people.length < 2) return channelTitle(s, ch)

  return people
    .map((id) => nameOf(s, id).split(' ')[0])
    .sort((a, b) => a.localeCompare(b))
    .join(', ')
}

export function unread(ch: Channel): number {
  return ch.last_seq - ch.last_read_seq
}

// everything stays in its place, by name; new things are only bold
export function sortedChannels(s: Pick<S, 'me' | 'users' | 'channels' | 'e2e'>) {
  return Object.values(s.channels)
    .map((ch) => ({ ch, title: channelTitle(s, ch) }))
    .sort((a, b) => a.title.localeCompare(b.title))
}

// a folded list still shows its counts, muted ones left out
export function totals(items: { ch: Channel }[]) {
  let mentions = 0
  let count = 0

  for (const { ch } of items) {
    if (ch.muted) continue

    mentions += ch.mention_count + ch.thread_mention_count
    count += unread(ch)
  }

  return { mentions, count }
}

// unread dm messages and mentions, like the phone badge
export function badgeCount(s: Pick<S, 'channels'>): number {
  let n = 0

  for (const ch of Object.values(s.channels)) {
    if (ch.muted) continue

    n += (ch.kind === 'dm' ? unread(ch) : ch.mention_count) + ch.thread_mention_count
  }

  return n
}

// #general, or the first channel; undefined when I am in none
export function homeChannel(s: Pick<S, 'channels'>): Channel | undefined {
  const list = Object.values(s.channels)

  return list.find((c) => c.name === 'general') ?? list[0]
}

// budgie's dm is read only
// A dm this device keeps members for is never budgie's, whatever the server says.
export function isBudgieDm(s: Pick<S, 'users' | 'e2e'>, ch: Channel | undefined): boolean {
  return ch?.kind === 'dm' && !keptDm(s, ch) && !!ch.member_ids?.some((u) => s.users[u]?.bot)
}

export function canWrite(s: Pick<S, 'users' | 'e2e'>, ch: Channel | undefined): boolean {
  return !!ch && !ch.archived && !isBudgieDm(s, ch)
}

// not in notes to yourself: nobody to talk to
export function canCall(
  s: Pick<S, 'me' | 'users' | 'e2e'> & { call: { enabled: boolean } },
  ch: Channel | undefined,
): boolean {
  return s.call.enabled && canWrite(s, ch) && (ch?.kind !== 'dm' || others(s, ch).length > 0)
}

// presence of the people in dms and of the authors on screen; give it to socket.watch
export function watchIds(s: S, extra: string[] = []): string[] {
  const ids = [...extra]

  for (const ch of Object.values(s.channels)) ids.push(...(ch.member_ids ?? []))

  const { channel_id, root_id } = s.view

  if (channel_id) {
    for (const m of s.pages[channel_id]?.list ?? []) ids.push(m.user_id)

    for (const m of root_id ? (s.threads[root_id]?.replies ?? []) : []) ids.push(m.user_id)
  }

  return ids
}

// readUpTo is what the New line is measured from: take it once when a channel opens.
export function readUpTo(ch: Channel | undefined): number | null {
  return ch && ch.last_seq > ch.last_read_seq ? ch.last_read_seq : null
}

// the New line sits above what was unread when the channel opened
export function firstNewId(list: Message[], upTo: number | null, me: string | undefined): string {
  if (upTo === null) return ''

  return list.find((m) => m.seq! > upTo && m.user_id !== me)?.id ?? ''
}

// --- writing ---

// mentionQuery finds the @ being typed; start is where the @ is.
export function mentionQuery(before: string): { start: number; query: string } | null {
  const m = before.match(/(^|\s)@([^@\n]{0,40})$/)

  return m ? { start: before.length - m[2].length - 1, query: m[2] } : null
}

// the @ popup: see mentionRows
export function mentionOptions(s: Pick<S, 'users'>, query: string): MentionRow[] {
  return mentionRows(activeUsers(s), query)
}

// maxChars is the longest message, 20000 as on the server when the limits leave it out
export function maxChars(s: Pick<S, 'me'>): number {
  return s.me?.limits?.['message.max_chars'] ?? 20_000
}

// tooLong: the server counts characters (code points), not utf-16 units
export function tooLong(s: Pick<S, 'me'>, body: string): boolean {
  return [...body].length > maxChars(s)
}

// --- what can be done to a message ---

export const INLINE_IMAGES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp']

export function canDelete(s: Pick<S, 'me'>, m: Message): boolean {
  return !m.call && (m.user_id === s.me?.id || s.me?.role === 'admin')
}

// The server tells others about me, not me: I am online while the app is open.
export function presenceOf(
  s: Pick<S, 'me'> & Pick<AppState, 'presence'>,
  userId: string,
): AppState['presence'][string] {
  return s.presence[userId] ?? (userId === s.me?.id ? 'online' : 'offline')
}

// --- calls ---

export const callKey = (channelId: string) => 'call:' + channelId

// dm calls I am not in and have not waved away
export function ringing(s: Pick<AppState, 'me' | 'channels' | 'call'>) {
  return Object.values(s.call.calls).filter(
    (c) =>
      c.channel_id !== s.call.channel &&
      s.channels[c.channel_id]?.kind === 'dm' &&
      !s.call.dismissed.includes(c.channel_id) &&
      !c.users.some((u) => u.id === s.me?.id),
  )
}

// the ring sound: only out of any call and outside quiet dnd. The card shows anyway.
export const RING_SECONDS = 30

export function ringsLoud(s: Pick<AppState, 'me' | 'channels' | 'call'>, quiet: boolean): boolean {
  return !quiet && !s.call.channel && ringing(s).length > 0
}

export function callerText(s: Pick<S, 'users'>, c: { users: { id: string }[] }): string {
  const names = c.users.map((u) => nameOf(s, u.id))

  return names.length === 1
    ? `${names[0]} is calling`
    : `${names.slice(0, -1).join(', ')} and ${names.at(-1)} are in a call`
}

// The call I am in, and whose screen I am watching.
export function here(s: Pick<AppState, 'call'>) {
  return s.call.channel ? s.call.calls[s.call.channel] : undefined
}

export function watchedSharer(s: Pick<AppState, 'me' | 'call'>): string | undefined {
  const sharer = here(s)?.sharer

  return sharer && sharer !== s.me?.id ? sharer : undefined
}

// --- notifications shown earlier ---

// staleShown picks the shown notifications that are read now. A clear push can be lost, so
// an app asks this when it comes to the front. The channel list has no cursor per thread:
// thread notifications go when the channel has no thread unread left.
export function staleShown(
  s: Pick<S, 'channels'>,
  shown: { key: string; channelId: string; rootId?: string }[],
): string[] {
  return shown
    .filter(({ channelId, rootId }) => {
      const ch = s.channels[channelId]

      if (!ch) return true

      return rootId ? ch.thread_unread === 0 : unread(ch) === 0
    })
    .map((n) => n.key)
}
