// core: the client logic apart from Svelte (api, state, crypto). The app gives createClient its platform.
export * from './types'
export * from './adapters'
export { Api, ApiError, errorText } from './api'
export { createClient, Client } from './client'
export { createStore, type Store } from './store'
export { Auth } from './auth'
export { E2e, EDIT_CLOSED } from './e2e'
export type { E2eState, Held, Opened, Pin, Plain, SealedFile, Shut, Trust } from './e2e'
export type { ShowCode } from './auth'
export { makeCrypto, KDF } from './crypto'
export type { Crypto, MyKey, Recipient, SecretKeys, Where } from './crypto'
export { State, viewKey, emptyState, whenText, PLAIN_TIMES, FOCUS_TIMES, URGENT_GAP } from './state'
export type { AppState, CallState, DndTime, Pending } from './state'
export { Socket } from './socket'
export { Calls } from './calls'
export { CallClient, againLabel, callOrder, SCREEN_CONSTRAINTS, STATS_EVERY } from './call'
export type {
  CallEvent,
  CallHost,
  CallInfo,
  CallPlatform,
  CallStatus,
  CallUser,
  ConnectionLike,
  SenderLike,
  StreamLike,
  TrackLike,
  TransceiverLike,
} from './call'
export { readStats, STATS_SECONDS, type Totals } from './call-stats'
export { callLineText, lineIsNews } from './call-line'
export * from './selectors'
export * from './push'
export * from './accounts'
export { parse, mentioned } from './markdown'
export * from './text'
export * from './nick'
export { rows, JOIN_MS, type Row } from './rows'
export { toggleMark, marksAt, type Mark, type Edit } from './marks'
export * from './list'
export * from './format'
export { dndNow, type DndNow } from './dnd'
export * from './remind'
export { RULES, passwordOk } from './password'
export { outdated, type AppVersion } from './version'
