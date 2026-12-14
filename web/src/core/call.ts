// The client side of a call, without UI and without the browser's globals: a platform
// gives its own host. PROTOCOL.md "Calls" has the rules.
// Everything that waits checks afterwards that it is still wanted: the user may have
// left, or a newer connection may have taken over, in the meantime.

import { readStats, STATS_SECONDS, type Totals } from './call-stats'

export type CallUser = { id: string; muted: boolean }
export type CallInfo = { channel_id: string; users: CallUser[]; sharer?: string }

export type CallEvent =
  | ({ type: 'call.updated' } & CallInfo)
  | { type: 'call.offer'; channel_id: string; ref: string; session: string; sdp: string }
  | { type: 'call.speakers'; channel_id: string; user_ids: string[] }
  | { type: 'call.ended'; channel_id: string; session: string; reason: string }
  | { type: 'call.error'; ref: string; code: string }

// The parts of WebRTC used here, so a browser and react-native-webrtc both fit.
export interface TrackLike {
  stop(): void
  onended: ((e?: any) => any) | null
  onmute: ((e?: any) => any) | null
  onunmute: ((e?: any) => any) | null
  contentHint?: string
  getSettings?(): {
    echoCancellation?: boolean
    noiseSuppression?: boolean
    autoGainControl?: boolean
  }
}

export interface SenderLike {
  replaceTrack(track: any): Promise<void>
  getParameters(): any
  setParameters(params: any): Promise<void>
}

export interface TransceiverLike {
  mid: string | null
  direction: string
  sender: SenderLike
}

export interface ConnectionLike {
  ontrack: ((e: any) => any) | null
  onconnectionstatechange: ((e?: any) => any) | null
  connectionState: string
  localDescription: { sdp?: string } | null
  setRemoteDescription(d: { type: 'offer'; sdp: string }): Promise<void>
  getTransceivers(): TransceiverLike[]
  createAnswer(): Promise<any>
  setLocalDescription(answer: any): Promise<void>
  getStats(): Promise<{ forEach(f: (s: any) => void): void }>
  close(): void
}

// A media stream; core only hands it to the app's players.
export type StreamLike = unknown

// What the platform gives for calls.
export interface CallPlatform {
  openMic(): Promise<TrackLike>
  openScreen(): Promise<TrackLike>
  newConnection(): ConnectionLike
  newStream(track: TrackLike): StreamLike
  // for the log: if the app is in the background, the network, the browser or device
  context(): { hidden: boolean; nettype?: string; ua: string }
}

export interface CallHost extends CallPlatform {
  me(): string | undefined
  send(frame: object): void
  later(f: () => void, ms: number): void
  now(): number
  changed(): void
}

export type CallStatus = 'idle' | 'joining' | 'connecting' | 'connected' | 'reconnecting'

const TRIES = 5
const REJOIN_WITHIN = 20_000
const TOO_FAST_RETRY = 1100
const SCREEN_BITRATE = 1_000_000
const SCREEN_FPS = 5
const MAX_NOTES = 20

export const STATS_EVERY = STATS_SECONDS * 1000

export const SCREEN_CONSTRAINTS = {
  video: { width: { max: 1920 }, height: { max: 1080 }, frameRate: { max: SCREEN_FPS } },
  audio: false,
}

const ERRORS: Record<string, string> = {
  forbidden: 'You cannot join this call.',
  full: 'This call is full.',
  failed: 'Could not start the call.',
  too_many_calls: 'You started too many calls. Try again in a minute.',
  removed: 'You left this conversation, so the call ended.',
  idle: 'The call ended because nobody spoke for 30 minutes.',
  shutdown: 'The server is restarting. Join again in a moment.',
}

const PORT_BLOCKED = 'Could not connect to the call. The media port may be blocked on this network.'

// How long a note about a share that did not work stays on screen.
const NOTE_MS = 8000

// What a call that ended can offer; nothing where trying again cannot work.
export function againLabel(error: string): string {
  if ([ERRORS.forbidden, ERRORS.full, ERRORS.removed].includes(error)) return ''

  return [ERRORS.failed, PORT_BLOCKED].includes(error) ? 'Try again' : 'Join again'
}

// Talking first, then the screen, then the rest, muted last. Inside those the order
// stays, so the list moves only when it has to.
export function callOrder(users: CallUser[], speaking: string[], sharer?: string): CallUser[] {
  const rank = (u: CallUser) =>
    speaking.includes(u.id) ? 0 : u.id === sharer ? 1 : u.muted ? 3 : 2

  return [...users].sort((a, b) => rank(a) - rank(b))
}

export class CallClient {
  status: CallStatus = 'idle'
  channel: string | undefined
  muted = false
  error = ''
  calls: Record<string, CallInfo> = {}
  speaking: string[] = []
  voices: StreamLike[] = []
  screenStream: StreamLike | null = null // what others share
  sharing = false // my screen is going out

  private session: string | undefined
  private ref = ''
  private refs = 0
  private attempt = 0 // a change means the user moved on from what was being waited for
  private tries = 0
  private pc: ConnectionLike | null = null
  private mic: TrackLike | null = null
  private socketLostAt = 0
  private screen: TrackLike | null = null
  private notes: string[] = [] // what happened since the last stats frame

  constructor(private host: CallHost) {}

  async join(channel: string) {
    if (this.channel === channel) return

    this.leave()
    const attempt = this.attempt

    this.channel = channel
    this.status = 'joining'
    this.host.changed()
    let mic: TrackLike | null = null

    try {
      mic = await this.host.openMic()
    } catch {
      if (attempt !== this.attempt) return

      // still join, to listen
      this.note('mic_denied')
      this.muted = true
      this.error = 'No microphone: you can listen, but others cannot hear you.'
    }

    if (attempt !== this.attempt) {
      mic?.stop()

      return
    }

    this.setMic(mic)
    this.sendJoin()
    this.host.changed()
  }

  leave() {
    this.attempt++

    // best effort: the server also ends it when the socket goes, the mic stops either way
    try {
      if (this.session) {
        this.host.send({
          type: 'call_leave',
          session: this.session,
          stats: this.notes.length ? { events: this.notes.join(',') } : undefined,
        })
      }
    } catch {
      // nothing to do
    }

    this.reset()
  }

  socketLost() {
    if (this.channel && !this.socketLostAt) this.note('socket_lost')

    if (this.socketLostAt) return

    const at = (this.socketLostAt = this.host.now())

    // the socket may never come back, the mic and screen still go at the deadline
    this.host.later(() => {
      if (this.socketLostAt === at) this.lostTooLong()
    }, REJOIN_WITHIN)
  }

  private lostTooLong() {
    if (!this.channel || this.status === 'idle') return

    this.attempt++
    this.reset()
    this.error = 'You lost the connection and left the call.'
    this.host.changed()
  }

  // Goes to the server with the next stats frame, also from a later connection.
  note(name: string) {
    if (this.notes.length < MAX_NOTES) {
      this.notes.push(`${name}@${Math.round(this.host.now() / 1000)}`)
    }
  }

  // The socket is back. Soon after, a new connection is the one simple way forward.
  // Much later the call is over on the server, and coming back to it with an open
  // mic is a surprise, so the user decides.
  socketBack() {
    if (this.channel && this.socketLostAt) this.note('socket_back')

    const lostFor = this.socketLostAt ? this.host.now() - this.socketLostAt : 0

    this.socketLostAt = 0

    if (!this.channel || this.status === 'idle') return

    if (lostFor > REJOIN_WITHIN) return this.lostTooLong()

    this.closeConnection()
    this.status = 'reconnecting'
    this.sendJoin()
    this.host.changed()
  }

  async toggleMute() {
    if (!this.channel) return

    const attempt = this.attempt
    const muted = !this.muted

    if (!muted && !this.mic) {
      try {
        const mic = await this.host.openMic()

        if (attempt !== this.attempt) {
          mic.stop()

          return
        }

        this.setMic(mic)
        this.error = ''
      } catch {
        if (attempt !== this.attempt) return

        this.error = 'No microphone.'
        this.host.changed()

        return
      }
    }

    this.muted = muted
    const session = this.session

    await this.micSender()
      ?.replaceTrack(muted ? null : this.mic)
      .catch(() => {})

    if (attempt !== this.attempt) return

    // a newer connection has told the server its own state with its answer
    if (session && session === this.session) {
      this.host.send({ type: 'call_mute', session, muted })
    }

    this.host.changed()
  }

  // Another mic was picked. The old one goes once the new one is open.
  async changeMic() {
    if (!this.channel) return

    const attempt = this.attempt
    let mic: TrackLike

    try {
      mic = await this.host.openMic()
    } catch {
      return // the one in use goes on
    }

    if (attempt !== this.attempt) {
      mic.stop()

      return
    }

    this.setMic(mic)

    if (!this.muted) {
      await this.micSender()
        ?.replaceTrack(mic)
        .catch(() => {})
    }

    this.host.changed()
  }

  // The seat is asked for only after the user has picked a screen, so an open
  // picker holds nothing. The track goes out when call.updated names me.
  async startShare() {
    if (!this.session || this.screen) return

    const attempt = this.attempt
    let track: TrackLike

    try {
      track = await this.host.openScreen()
    } catch {
      return // the user cancelled the picker
    }

    if (attempt !== this.attempt || this.screen) {
      track.stop()

      return
    }

    track.contentHint = 'detail'
    track.onended = () => this.stopShare()
    this.screen = track
    this.askSeat()
    this.host.changed()
  }

  stopShare() {
    if (!this.screen) return

    this.dropScreen()

    // also when the seat was only asked for: it may be on its way to me
    if (this.session) this.host.send({ type: 'call_share', session: this.session, on: false })

    this.host.changed()
  }

  setCalls(list: CallInfo[]) {
    this.calls = Object.fromEntries(list.map((c) => [c.channel_id, c]))
    this.host.changed()
  }

  handle(e: CallEvent) {
    switch (e.type) {
      case 'call.updated':
        this.onUpdated(e)
        break
      case 'call.offer':
        void this.onOffer(e)
        break
      case 'call.speakers':
        if (e.channel_id === this.channel) this.speaking = e.user_ids

        break
      case 'call.ended':
        this.onEnded(e)
        break
      case 'call.error':
        this.onError(e)
        break
    }

    this.host.changed()
  }

  private shortNote(text: string) {
    this.error = text
    this.host.later(() => {
      if (this.error !== text) return

      this.error = ''
      this.host.changed()
    }, NOTE_MS)
  }

  private sendJoin() {
    this.session = undefined
    this.ref = String(++this.refs)
    this.host.send({
      type: 'call_join',
      channel_id: this.channel,
      ref: this.ref,
      muted: this.muted,
    })
  }

  private askSeat() {
    this.host.send({ type: 'call_share', session: this.session, on: true })
  }

  private async onOffer(e: Extract<CallEvent, { type: 'call.offer' }>) {
    if (e.ref !== this.ref) {
      // the answer to a join given up on: without this the server holds a seat for me
      this.host.send({ type: 'call_leave', session: e.session })

      return
    }

    this.closeConnection()
    this.session = e.session
    this.status = 'connecting'
    const pc = this.host.newConnection()

    this.pc = pc

    pc.ontrack = (t: { track: TrackLike; transceiver: TransceiverLike }) => {
      if (this.pc !== pc) return

      const stream = this.host.newStream(t.track)

      if (t.transceiver.mid === '5') this.screenStream = stream
      else this.voices = [...this.voices, stream]

      this.host.changed()
    }

    pc.onconnectionstatechange = () => {
      if (this.pc !== pc) return

      this.note(`pc_${pc.connectionState}`)

      if (pc.connectionState === 'connected') {
        this.status = 'connected'
        this.tries = 0
        this.host.changed()
      } else if (pc.connectionState === 'failed') {
        this.retry()
      }
    }

    try {
      await pc.setRemoteDescription({ type: 'offer', sdp: e.sdp })

      if (this.pc !== pc) return

      for (const t of pc.getTransceivers()) {
        if (t.mid === '0' || t.mid === '1') t.direction = 'sendonly'
      }

      if (!this.muted && this.mic) await this.micSender()?.replaceTrack(this.mic)

      const answer = await pc.createAnswer()

      await pc.setLocalDescription(answer)

      if (this.pc !== pc) return

      this.host.send({ type: 'call_answer', session: e.session, sdp: pc.localDescription?.sdp })
      // muted may have changed since the join, when there was no session to say it on
      this.host.send({ type: 'call_mute', session: e.session, muted: this.muted })

      if (this.screen) this.askSeat() // sharing went on through a reconnect

      this.watchStats(pc, e.session)
    } catch {
      if (this.pc === pc) this.retry()
    }

    this.host.changed()
  }

  // Tells the server every so often how this connection is doing. With the socket gone
  // no frame goes out, and what was noted waits for the next one.
  private watchStats(pc: ConnectionLike, session: string) {
    let totals: Totals = {}
    let first = true
    let lastAt = this.host.now()
    const tick = async () => {
      if (this.pc !== pc) return

      if (!this.socketLostAt) {
        try {
          const report = await pc.getStats()

          if (this.pc !== pc) return

          const now = this.host.now()
          const read = readStats(report, totals, (now - lastAt) / 1000 || undefined)

          totals = read.totals
          lastAt = now
          const { hidden, nettype, ua } = this.host.context()
          const mic = this.mic?.getSettings?.()

          this.host.send({
            type: 'call_stats',
            session,
            stats: {
              ...read.stats,
              status: this.status,
              muted: this.muted,
              sharing: this.sharing,
              hidden,
              nettype,
              aec: mic?.echoCancellation,
              ns: mic?.noiseSuppression,
              agc: mic?.autoGainControl,
              ua: first ? ua : undefined,
              events: this.notes.join(',') || undefined,
            },
          })
          this.notes = []
          first = false
        } catch {
          // no numbers this time
        }
      }

      this.host.later(tick, STATS_EVERY)
    }

    this.host.later(tick, STATS_EVERY)
  }

  // Keeps the list of calls and nothing else; for updates that are not new any more.
  noteCall(e: CallInfo) {
    // no users means the call is over
    if (e.users?.length) {
      this.calls = {
        ...this.calls,
        [e.channel_id]: { channel_id: e.channel_id, users: e.users, sharer: e.sharer },
      }
    } else {
      const { [e.channel_id]: _, ...rest } = this.calls

      this.calls = rest
    }

    this.host.changed()
  }

  private onUpdated(e: CallInfo) {
    this.noteCall(e)

    // with the socket gone this may be about a connection that is being replaced
    if (this.socketLostAt) return

    if (e.channel_id !== this.channel || !this.session) return

    const mine = e.sharer === this.host.me()

    if (!this.screen) {
      // an old event, or a share that ended on the way: no seat stays empty for me
      if (mine) this.host.send({ type: 'call_share', session: this.session, on: false })

      return
    }

    if (mine && !this.sharing) void this.sendScreen()
    else if (!mine && this.sharing) this.dropScreen() // the seat was lost
  }

  private async sendScreen() {
    const sender = this.screenSender()
    const screen = this.screen

    if (!sender || !screen) return

    const attempt = this.attempt

    this.sharing = true
    const current = () =>
      attempt === this.attempt && this.screen === screen && this.screenSender() === sender

    try {
      await sender.replaceTrack(screen)
    } catch {
      // nothing goes out, so the seat must not stay taken
      if (current()) {
        this.note('share_failed')
        this.stopShare()
        this.shortNote('Could not share the screen.')
        this.host.changed()
      }

      return
    }

    if (!current()) return

    try {
      const params = sender.getParameters()

      if (params.encodings?.[0]) {
        params.encodings[0].maxBitrate = SCREEN_BITRATE
        params.encodings[0].maxFramerate = SCREEN_FPS
      }

      params.degradationPreference = 'maintain-resolution'
      await sender.setParameters(params)
    } catch {
      // limits could not be set: the track goes out with the browser's own
    }
  }

  private onEnded(e: Extract<CallEvent, { type: 'call.ended' }>) {
    if (e.session !== this.session) return // a connection already replaced

    if (e.reason === 'failed') {
      this.retry()
    } else {
      const text = ERRORS[e.reason] ?? ''

      this.attempt++
      this.reset()
      this.error = text
    }
  }

  private onError(e: Extract<CallEvent, { type: 'call.error' }>) {
    if (e.code === 'share_taken') {
      if (e.ref === this.session) {
        this.dropScreen()
        this.shortNote('Someone else is sharing their screen.')
      }

      return
    }

    if (e.ref !== this.ref) return

    if (e.code === 'too_fast') {
      this.joinLater(TOO_FAST_RETRY)

      return
    }

    const text = ERRORS[e.code] ?? ERRORS.failed

    this.attempt++
    this.reset()
    this.error = text
  }

  // A connection that broke is not repaired: join again, a few times.
  private retry() {
    this.note('retry')
    this.closeConnection()

    if (++this.tries > TRIES) {
      this.attempt++
      this.reset()
      this.error = PORT_BLOCKED
      this.host.changed()

      return
    }

    this.session = undefined
    this.status = 'reconnecting'
    this.joinLater(Math.min(8000, 1000 * 2 ** (this.tries - 1)))
  }

  // Joins again later, unless another join has gone out by then.
  private joinLater(ms: number) {
    const ref = this.ref

    this.host.later(() => {
      if (ref === this.ref && this.channel && !this.session) this.sendJoin()
    }, ms)
  }

  // A mic can go away: a headset drops, a device is unplugged. Nothing would go out
  // while the screen says unmuted, so it counts as muted from there on.
  private setMic(mic: TrackLike | null) {
    // two prompts can be open: only the last mic stays
    if (this.mic && this.mic !== mic) {
      this.mic.onended = this.mic.onmute = this.mic.onunmute = null
      this.mic.stop()
    }

    if (mic) {
      // the system took the mic for a while, a phone call for one
      mic.onmute = () => this.note('mic_muted')
      mic.onunmute = () => this.note('mic_unmuted')

      mic.onended = () => {
        if (this.mic !== mic) return

        this.note('mic_stopped')
        this.mic = null
        this.muted = true
        this.error = 'The microphone stopped.'

        if (this.session) this.host.send({ type: 'call_mute', session: this.session, muted: true })

        this.host.changed()
      }
    }

    this.mic = mic
  }

  private transceiver(mid: string) {
    return this.pc?.getTransceivers().find((t) => t.mid === mid)
  }
  private micSender() {
    return this.transceiver('0')?.sender
  }
  private screenSender() {
    return this.transceiver('1')?.sender
  }

  private dropScreen() {
    const s = this.screen

    this.screen = null
    this.sharing = false

    if (s) {
      s.onended = null
      s.stop()
    }

    void this.screenSender()
      ?.replaceTrack(null)
      .catch(() => {})
  }

  private closeConnection() {
    const pc = this.pc

    this.pc = null
    this.sharing = false // a new connection has to ask for the seat again
    this.voices = []
    this.screenStream = null
    this.speaking = []

    if (pc) {
      pc.ontrack = null
      pc.onconnectionstatechange = null
      pc.close()
    }
  }

  private reset() {
    this.dropScreen()
    this.closeConnection()
    const mic = this.mic

    this.mic = null

    if (mic) {
      mic.onended = mic.onmute = mic.onunmute = null
      mic.stop()
    }

    this.session = undefined
    this.ref = ''
    this.channel = undefined
    this.status = 'idle'
    this.muted = false
    this.error = ''
    this.tries = 0
    this.socketLostAt = 0
    this.notes = []
    this.host.changed()
  }
}
