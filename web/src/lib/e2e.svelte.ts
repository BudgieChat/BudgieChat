// Encrypted dms for the components: core's E2e. Each read first touches s(), so a
// screen reads again when core changes, e.g. when a pin or a key changes.
import type { Channel, Message } from '@budgiechat/core'
import { client, s } from './client.svelte'

export type { SealedFile } from '@budgiechat/core'

const x = client.e2e

export const e2e = {
  get pending() {
    return s().e2e.pending // user id -> a new key waiting for approval
  },
  get noRecovery() {
    return s().e2e.noRecovery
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
export const keyAlarm = read(() => x.keyAlarm())
export const searchable = read((m: Message) => client.state.searchable(m))
export const isDm = read((id: string) => x.isDm(id))
export const encrypts = read((ch: Channel | undefined) => x.encrypts(ch))
export const blocked = read((ch: Channel | undefined) => x.blocked(ch))
export const alarming = (why: string) => x.alarming(why)
export const plainOf = read((m: Message, also?: Channel | null) => x.plainOf(m, also))
export const isVerified = read((userId: string) => x.isVerified(userId))
export const changesIn = read((id: string) => x.changesIn(id))
// a dm whose members the user confirms once before writing
export const toConfirm = read((id: string) => s().e2e.confirm.includes(id))
// an encrypted dm this device cannot write to takes no edits; nor does a message it cannot read
export const editable = (m: Message, canWrite: boolean) =>
  canWrite && read((msg: Message) => client.state.canEdit(msg))(m)

export const unlock = x.unlock.bind(x)
export const openFile = x.openFile.bind(x)
export const securityCode = x.securityCode.bind(x)
export const verifyCode = x.verifyCode.bind(x)
export const approveKey = x.approveKey.bind(x)
export const confirmMembers = x.confirm.bind(x)
