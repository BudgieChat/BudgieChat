// The call of this account, for the screens. Ring tones, media elements and picking
// devices are the app's.
import type { Api } from './api'
import {
  CallClient,
  type CallEvent,
  type CallInfo,
  type CallPlatform,
  type TrackLike,
} from './call'
import type { AppState, CallState } from './state'
import type { Store } from './store'

export interface CallsOptions {
  api: Api
  store: Store<AppState>
  platform?: CallPlatform
  send: (frame: object) => void
}

const NO_CALLS: CallPlatform = {
  openMic: () => Promise.reject(new Error('no calls here')),
  openScreen: () => Promise.reject(new Error('no calls here')),
  newConnection: () => {
    throw new Error('no calls here')
  },
  newStream: (t: TrackLike) => t,
  context: () => ({ hidden: false, ua: '' }),
}

export class Calls {
  readonly client: CallClient
  private o: CallsOptions
  private sharerBefore: string | undefined
  private listing: CallEvent[] | null = null // updates that come while the list is on its way

  constructor(o: CallsOptions) {
    this.o = o
    const p = o.platform ?? NO_CALLS

    this.client = new CallClient({
      me: () => o.store.get().me?.id,
      send: (frame) => o.send(frame),
      openMic: () => p.openMic(),
      openScreen: () => p.openScreen(),
      newConnection: () => p.newConnection(),
      newStream: (track) => p.newStream(track),
      context: () => p.context(),
      later: (f, ms) => void setTimeout(f, ms),
      now: () => Date.now(),
      changed: () => this.changed(),
    })
  }

  private get call() {
    return this.o.store.get().call
  }

  private patch(p: Partial<CallState>) {
    this.o.store.set({ call: { ...this.call, ...p } })
  }

  // a click on another call's Join should not silently end the one I am in: the app asks
  // first when this says the user is in another call
  inOtherCall(id: string): boolean {
    return !!this.call.channel && this.call.channel !== id
  }

  join(id: string) {
    return this.client.join(id)
  }

  hideScreen(hidden: boolean) {
    this.patch({ screenHidden: hidden })
  }

  // waves a ringing dm call away; the next call there rings again
  dismiss(id: string) {
    if (!this.call.dismissed.includes(id)) {
      this.patch({ dismissed: [...this.call.dismissed, id] })
    }
  }

  // the user closed the note of a call that ended
  clearError() {
    this.client.error = ''
    this.patch({ error: '' })
  }

  private changed() {
    const c = this.client
    const me = this.o.store.get().me?.id
    // a screen that starts opens by itself, also after the last one was hidden
    const sharer = c.channel ? c.calls[c.channel]?.sharer : undefined
    const screenHidden = sharer !== this.sharerBefore ? false : this.call.screenHidden

    this.sharerBefore = sharer
    // a dismissed call is over, so the next one rings again
    const dismissed = this.call.dismissed.filter((id) => c.calls[id])

    // whoever stays after I hang up is not calling me
    for (const info of Object.values(c.calls)) {
      if (info.users.some((u) => u.id === me) && !dismissed.includes(info.channel_id)) {
        dismissed.push(info.channel_id)
      }
    }

    this.patch({
      screenHidden,
      dismissed,
      last: c.channel ?? this.call.last,
      status: c.status,
      channel: c.channel,
      muted: c.muted,
      sharing: c.sharing,
      error: c.error,
      calls: c.calls,
      speaking: c.speaking,
      voices: c.voices,
      screen: c.screenStream,
    })
  }

  // --- the socket calls these three ---

  event(e: CallEvent) {
    if (this.listing && e.type === 'call.updated') this.listing.push(e)

    this.client.handle(e)
  }

  socketLost() {
    this.client.socketLost()
  }

  async reconnected() {
    this.client.socketBack()
    // a newer reconnect puts its own buffer here, and then this one is over
    const mine: CallEvent[] = (this.listing = [])

    for (let wait = 1000; wait <= 8000; wait *= 2) {
      try {
        const r: { enabled: boolean; calls: CallInfo[] } = await this.o.api.calls()

        if (this.listing !== mine) return

        this.patch({ enabled: r.enabled })
        this.client.setCalls(r.calls)

        // already handled when they came; only the list had to catch up
        for (const e of mine) if (e.type === 'call.updated') this.client.noteCall(e)

        // the server came back with calls off: its join would get no answer
        if (!r.enabled && this.client.channel) this.client.leave()

        break
      } catch {
        await new Promise<void>((resolve) => void setTimeout(resolve, wait))
      }
    }

    if (this.listing === mine) this.listing = null
  }
}
