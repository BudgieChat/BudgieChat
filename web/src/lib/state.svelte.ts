// App state for the components: core's store, read through s(), and core's calls.
import * as core from '@budgiechat/core'
import type { Channel, Me, User } from '@budgiechat/core'
import { client, s } from './client.svelte'

export { viewKey, unread, type Pending } from '@budgiechat/core'
export { watchSession } from './client.svelte'

export const app = {
  get me() {
    return s().me
  },
  get users() {
    return s().users // everyone, deactivated people too
  },
  get channels() {
    return s().channels // the channels I am in
  },
  get presence() {
    return s().presence // missing means offline
  },
  get ready() {
    return s().ready // the first sync is done
  },
  get online() {
    return s().online // the socket is open and synced
  },
  get parked() {
    return s().parked // the server closed this tab's socket for a newer one
  },
  get focused() {
    return s().focused // the tab is visible and focused
  },
}

// message lists by key, read only: core replaces them
const byKey = <T>(pick: () => Record<string, T>) => ({ get: (key: string) => pick()[key] })
export const pages = byKey(() => s().pages) // channel id -> newest messages
export const threads = byKey(() => s().threads) // root id -> thread
export const pending = byKey(() => s().pending) // view key -> my unsent messages
export const typing = byKey(() => s().typing) // view key -> user ids
export const members = byKey(() => s().members) // channel id -> user ids

// --- people and channels ---

export const nameOf = (id: string) => core.nameOf(s(), id)
export const activeUsers = () => core.activeUsers(s())
export const channelTitle = (ch: Channel) => core.channelTitle(s(), ch)

export const loadMe = () => client.state.loadMe()
export const setMe = (me: Me) => client.state.setMe(me)
export const putUser = (u: User) => client.state.putUser(u)
export const putChannel = (ch: Channel) => client.state.putChannel(ch)

// --- messages ---

const st = client.state
export const loadMembers = st.loadMembers.bind(st)
export const openChannel = st.openChannel.bind(st)
export const loadOlder = st.loadOlder.bind(st)
export const openThread = st.openThread.bind(st)
export const send = st.send.bind(st)
export const retry = st.retry.bind(st)
export const discard = st.discard.bind(st)
export const editMessage = st.editMessage.bind(st)
export const deleteMessage = st.deleteMessage.bind(st)
export const toggleReaction = st.toggleReaction.bind(st)
