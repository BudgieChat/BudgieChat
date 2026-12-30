// The server's API for the pages. The calls, the types and the errors are core's.
import { client } from './client.svelte'

export { ApiError, errorText } from '@budgiechat/core'
export { DEVICE } from './client.svelte'
export type {
  Block,
  CallLine,
  Channel,
  DataExport,
  DND,
  Envelope,
  Erasure,
  FileInfo,
  Footprint,
  Inline,
  License,
  Limits,
  Me,
  Message,
  MessageInfo,
  NotifyLevel,
  PublicChannel,
  PublicKey,
  Reaction,
  Reminder,
  Report,
  ReportReason,
  Role,
  ServerEvent,
  Setting,
  Status,
  SyncPage,
  User,
} from '@budgiechat/core'

// api calls /api + path with a JSON body, for the calls core has no method for
export function api<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  return client.api.request<T>(method, path, body)
}

export const fileURL = (id: string) => client.api.fileURL(id)
