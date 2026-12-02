// Everything the operating system does for core. An app gives these to createClient.
import type { Device } from './types'
import type { CallPlatform } from './call'

export interface ResponseLike {
  ok: boolean
  status: number
  statusText: string
  headers: { get(name: string): string | null }
  json(): Promise<any>
  arrayBuffer(): Promise<ArrayBuffer>
}

export type FetchLike = (
  url: string,
  init: { method: string; headers?: Record<string, string>; body?: unknown },
) => Promise<ResponseLike>

export interface SocketLike {
  readonly readyState: number // 1 is open
  onmessage: ((e: { data: any }) => void) | null
  onclose: ((e: { code: number }) => void) | null
  send(text: string): void
  close(): void
}

// A browser cannot set headers on a websocket and uses its cookie; an app sends the token.
export type OpenSocket = (url: string, token: string | null) => SocketLike

// May throw (private mode, a locked keychain): core goes on with what is in memory.
export interface KeyValueStore {
  get(key: string): string | null | Promise<string | null>
  set(key: string, value: string): void | Promise<void>
  remove(key: string): void | Promise<void>
  keys?(): string[] | Promise<string[]> // a phone's keychain cannot list its entries
}

export interface KeyPair {
  publicKey: Uint8Array
  privateKey: Uint8Array
}

type Bytes = Uint8Array | string

// libsodium, with the names and arguments of libsodium-wrappers: the web gives that
// library, an app gives @budgie/sodium.
export interface Sodium {
  base64_variants: { ORIGINAL: number }
  crypto_aead_xchacha20poly1305_ietf_NPUBBYTES: number
  crypto_pwhash_ALG_ARGON2ID13: number
  crypto_secretstream_xchacha20poly1305_ABYTES: number
  crypto_secretstream_xchacha20poly1305_TAG_MESSAGE: number
  crypto_secretstream_xchacha20poly1305_TAG_FINAL: number
  randombytes_buf(length: number): Uint8Array
  memzero(bytes: Uint8Array): void
  to_string(bytes: Uint8Array): string
  to_base64(bytes: Bytes, variant?: number): string
  from_base64(text: string, variant?: number): Uint8Array
  crypto_generichash(length: number, message: Bytes, key?: Bytes | null): Uint8Array
  crypto_pwhash(
    length: number,
    password: Bytes,
    salt: Uint8Array,
    ops: number,
    mem: number,
    alg: number,
  ): Uint8Array
  // off the JS thread, where the platform can; crypto_pwhash blocks for about a second
  crypto_pwhash_async?(
    length: number,
    password: Bytes,
    salt: Uint8Array,
    ops: number,
    mem: number,
    alg: number,
  ): Promise<Uint8Array>
  crypto_aead_xchacha20poly1305_ietf_keygen(): Uint8Array
  crypto_aead_xchacha20poly1305_ietf_encrypt(
    message: Bytes,
    ad: Bytes | null,
    nsec: null,
    nonce: Uint8Array,
    key: Uint8Array,
  ): Uint8Array
  crypto_aead_xchacha20poly1305_ietf_decrypt(
    nsec: null,
    cipher: Uint8Array,
    ad: Bytes | null,
    nonce: Uint8Array,
    key: Uint8Array,
  ): Uint8Array
  crypto_box_keypair(): KeyPair
  crypto_box_seal(message: Bytes, publicKey: Uint8Array): Uint8Array
  crypto_box_seal_open(
    cipher: Uint8Array,
    publicKey: Uint8Array,
    privateKey: Uint8Array,
  ): Uint8Array
  crypto_scalarmult_base(privateKey: Uint8Array): Uint8Array
  crypto_sign_keypair(): KeyPair
  crypto_sign_detached(message: Bytes, privateKey: Uint8Array): Uint8Array
  crypto_sign_verify_detached(signature: Uint8Array, message: Bytes, publicKey: Uint8Array): boolean
  crypto_secretstream_xchacha20poly1305_keygen(): Uint8Array
  crypto_secretstream_xchacha20poly1305_init_push(key: Uint8Array): {
    state: any
    header: Uint8Array
  }
  crypto_secretstream_xchacha20poly1305_push(
    state: any,
    message: Bytes,
    ad: Bytes | null,
    tag: number,
  ): Uint8Array
  crypto_secretstream_xchacha20poly1305_init_pull(header: Uint8Array, key: Uint8Array): any
  crypto_secretstream_xchacha20poly1305_pull(
    state: any,
    cipher: Uint8Array,
    ad?: Bytes | null,
  ): { message: Uint8Array; tag: number } | false
}

// One to show on the device. key replaces an older one with the same key.
export interface Shown {
  key: string
  title: string
  body?: string
  channelId?: string
  rootId?: string
}

// Permission and what a tap does stay with the app.
export interface Notifier {
  show(n: Shown): void
  close(key: string): void
}

// What the activity frame says: a desktop or the web sends idle_s and locked, a phone foreground.
export type Activity = { idle_s: number; locked: boolean } | { foreground: boolean }

// An account that is not the one on screen answers focused() false.
export interface Lifecycle {
  activity(): Activity
  focused(): boolean // this app or tab, and this account, is what the user looks at
  // call it when any of these change, and on input after a minute without any
  onChange(f: () => void): () => void
}

// What goes up as a file: bytes core made, or something only the platform can read.
export interface UploadFile {
  name: string
  mime: string
  size: number
  data: unknown // what the platform's form takes: a File, a { uri }, or bytes
  bytes(): Promise<Uint8Array> // the content, for a file that must be encrypted first
}

export interface Platform {
  fetch?: FetchLike // globalThis.fetch without it
  openSocket: OpenSocket
  // scope is the workspace uid: two servers can both have a user 1. The web has one
  // account per browser and may ignore it.
  storage(scope: string): KeyValueStore
  secureStorage(scope: string): KeyValueStore // the keychain on a phone
  sodium: () => Promise<Sodium> // lazy: it is big, and most of a login page never needs it
  randomBytes(n: number): Uint8Array // for client ids, before libsodium has loaded
  // a multipart body with one part named file; data may also be a Uint8Array core made
  form(file: { name: string; mime: string; data: unknown }): unknown
  notify?: Notifier
  lifecycle?: Lifecycle
  call?: CallPlatform // no calls without it
}

export interface Config {
  server: string // '' for the web, where it is the page's own origin
  token: string | null // null for the web, which has a cookie
  device: Device
  platform: Platform
  secure?: boolean // encrypted dms need https; by the server's url without this
  onSessionEnded?: (reason: 'unauthorized' | 'closed' | 'logout') => void
  onAccountMismatch?: () => void // another user is logged in on this cookie
}
