// Encrypted dms for the components: core's E2e. Each read first touches s(), so a
// screen reads again when core changes, e.g. when a message finishes decrypting.
import type { Channel, Message } from '@budgiechat/core'
import { client, s } from './client.svelte'

export type { KeyRequest, SealedFile } from '@budgiechat/core'

const x = client.e2e

export const e2e = {
  get pins() {
    return s().e2e.pins // user id -> pin
  },
  get requests() {
    return s().e2e.requests // others asking me for their old keys
  },
  get asked() {
    return s().e2e.asked // dms where my own request is open
  },
  get missing() {
    return s().e2e.missing // dms with messages sealed to none of my keys
  },
}

const read =
  <A extends unknown[], R>(f: (...a: A) => R) =>
  (...a: A): R => {
    void s()
    return f(...a)
  }

export const active = read(() => x.active())
export const myKey = read(() => x.myKey())
export const tampered = read(() => x.tampered())
export const wasEncrypted = read((ch: Channel | undefined) => x.wasEncrypted(ch))
export const encrypts = read((ch: Channel | undefined) => x.encrypts(ch))
export const blocked = read((ch: Channel | undefined) => x.blocked(ch))
export const alarming = (why: string) => x.alarming(why)
export const changed = read((ch: Channel | undefined) => x.changed(ch))
export const unconfirmed = read((ch: Channel | undefined) => x.unconfirmed(ch))
export const plainOf = read((m: Message) => x.plainOf(m))
// an encrypted dm this device cannot write to takes no edits; nor does a message it cannot read
export const editable = (m: Message, canWrite: boolean) =>
  canWrite && read((msg: Message) => client.state.canEdit(msg))(m)

export const rememberKeys = x.rememberKeys.bind(x)
export const unlock = x.unlock.bind(x)
export const retryFailed = x.retryFailed.bind(x)
export const forget = x.forget.bind(x)
export const openFile = x.openFile.bind(x)
export const askAgain = x.askAgain.bind(x)
export const closeMine = x.closeMine.bind(x)
export const myCode = x.myCode.bind(x)
export const decline = x.decline.bind(x)
export const giveBack = x.giveBack.bind(x)
export const securityCode = x.securityCode.bind(x)
export const trust = x.trust.bind(x)
