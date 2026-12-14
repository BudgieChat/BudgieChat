// Pushes carry only ids; the client writes the notification. PROTOCOL.md "Pushes".
import { parse } from './markdown'
import { plainText } from './text'
import type { Channel, CallLine, Message } from './types'

export const NEW_MESSAGE = 'New message'

// Where a tapped push leads. The rest of a push is for the native extension and service.
export interface PushTarget {
  workspace: string
  channelId?: string // a digest has none
  messageId?: string
  rootId?: string
}

// The key of a shown notification: a newer one with the same key replaces it. The workspace
// is in it, so channel 4 of one server never replaces channel 4 of another.
export function collapseKey(workspace: string, channelId: string, rootId?: string | null): string {
  return rootId ? `t:${workspace}:${rootId}` : `c:${workspace}:${channelId}`
}

export const digestKey = (workspace: string) => `d:${workspace}`

const WORKSPACE = /^[0-9a-f]{32}$/
const str = (v: unknown) => (typeof v === 'string' && v ? v : undefined)

// pushTarget reads a payload of APNs or FCM; null when it is not one of ours.
export function pushTarget(data: Record<string, unknown>): PushTarget | null {
  const workspace = str(data.workspace)

  if (!workspace || !WORKSPACE.test(workspace)) return null

  return {
    workspace,
    channelId: str(data.channel_id),
    messageId: str(data.message_id),
    rootId: str(data.root_id),
  }
}

export const digestTitle = (count: number) =>
  count === 1 ? '1 unread message' : `${count} unread messages`

// What a notification says. A dm has the sender as title, a channel #channel and
// "Sender: text" as body. decrypted is the text of an encrypted message, where the app
// could open it; without it the notification says so and no more. sealed: a dm, so
// plain text in it came from the server and is not shown.
export function notificationText(
  m: Pick<Message, 'body' | 'files' | 'e2e'> & { call?: CallLine },
  ch: Pick<Channel, 'kind' | 'name'> | null,
  sender: string,
  nameOf: (id: string) => string,
  decrypted?: string,
  sealed = false,
): { title: string; body: string } {
  const text = m.call
    ? 'Missed call'
    : m.e2e
      ? (decrypted ?? 'Encrypted message')
      : sealed
        ? 'Unencrypted message'
        : plainText(parse(m.body), nameOf) || (m.files.length ? 'sent a file' : '')
  const dm = !ch || ch.kind === 'dm'

  return {
    title: dm ? sender : '#' + ch.name,
    body: (dm ? text : `${sender}: ${text}`).slice(0, 200),
  }
}
