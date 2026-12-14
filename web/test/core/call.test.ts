import { beforeEach, describe, expect, it, vi } from 'vitest'
import { againLabel, callOrder, CallClient, STATS_EVERY, type CallHost } from '../../src/core/call'

// A fake of what the browser gives. Each async step can be held open, so tests
// can do something else in the middle of it, the way a user or the network does.
type Gate = { promise: Promise<void>; open: () => void }

function gate(): Gate {
  let open = () => {}
  const promise = new Promise<void>((r) => (open = r))

  return { promise, open }
}

class FakeSender {
  track: unknown = null
  params: { encodings: Record<string, unknown>[]; degradationPreference?: string } = {
    encodings: [{}],
  }
  replaceTrack = vi.fn(async (t: unknown) => {
    this.track = t
  })
  getParameters = () => this.params
  setParameters = vi.fn(async (p: FakeSender['params']) => {
    this.params = p
  })
}

class FakePC {
  connectionState = 'new'
  closed = false
  ontrack: ((t: unknown) => void) | null = null
  onconnectionstatechange: (() => void) | null = null
  localDescription: { sdp: string } | null = null
  remoteGate: Gate | null = null
  transceivers = ['0', '1', '2', '3', '4', '5'].map((mid) => ({
    mid,
    direction: 'recvonly',
    sender: new FakeSender(),
  }))
  getStats = vi.fn(async () => new Map<string, unknown>())
  async setRemoteDescription() {
    if (this.remoteGate) await this.remoteGate.promise
  }
  getTransceivers() {
    return this.transceivers
  }
  async createAnswer() {
    return { type: 'answer', sdp: 'answer' }
  }
  async setLocalDescription(a: { sdp: string }) {
    this.localDescription = a
  }
  close() {
    this.closed = true
  }
  state(s: string) {
    this.connectionState = s
    this.onconnectionstatechange?.()
  }
  track(mid: string) {
    this.ontrack?.({ track: { mid }, transceiver: { mid } })
  }
}

const track = () => ({ stop: vi.fn(), onended: null as null | (() => void), contentHint: '' })

type Track = ReturnType<typeof track>

let frames: Record<string, unknown>[]
let pcs: FakePC[]
let timers: { f: () => void; ms: number }[]
let statsTimers: { f: () => Promise<void> | void }[]
let micGate: Gate | null
let micFails: boolean
let mics: Track[]
let screens: Track[]
let screenFails: boolean
let nextRemoteGate: Gate | null
let client: CallClient
let clock = 0

const flush = async () => {
  for (let i = 0; i < 10; i++) await Promise.resolve()
}
const of = (type: string) => frames.filter((f) => f.type === type)
const last = (type: string) => of(type).at(-1) as Record<string, string>

beforeEach(() => {
  frames = []
  pcs = []
  timers = []
  statsTimers = []
  micGate = null
  micFails = false
  mics = []
  screens = []
  screenFails = false
  nextRemoteGate = null
  clock = 0
  const host: CallHost = {
    me: () => '1',
    send: (f) => frames.push(f as Record<string, unknown>),
    openMic: async () => {
      if (micGate) await micGate.promise

      if (micFails) throw new Error('denied')

      const t = track()

      mics.push(t)

      return t as unknown as MediaStreamTrack
    },
    openScreen: async () => {
      if (screenFails) throw new Error('cancelled')

      const t = track()

      screens.push(t)

      return t as unknown as MediaStreamTrack
    },
    newConnection: () => {
      const pc = new FakePC()

      pc.remoteGate = nextRemoteGate
      nextRemoteGate = null
      pcs.push(pc)

      return pc as unknown as RTCPeerConnection
    },
    newStream: (t) => ({ t }) as unknown as MediaStream,
    later: (f, ms) => (ms === STATS_EVERY ? statsTimers.push({ f }) : timers.push({ f, ms })),
    now: () => clock,
    changed: () => {},
    context: () => ({ hidden: false, nettype: '4g', ua: 'test browser' }),
  }

  client = new CallClient(host)
})

// joins and answers the offer: a session s on connection pc
async function joined(channel = '7', session = '10') {
  await client.join(channel)
  client.handle({
    type: 'call.offer',
    channel_id: channel,
    ref: last('call_join').ref,
    session,
    sdp: 'offer',
  })
  await flush()

  return pcs.at(-1)!
}

describe('joining', () => {
  it('answers the one offer, sends the mic on mid 0 and connects', async () => {
    const pc = await joined()

    expect(last('call_answer')).toEqual({ type: 'call_answer', session: '10', sdp: 'answer' })
    expect(last('call_mute')).toEqual({ type: 'call_mute', session: '10', muted: false })
    expect(pc.transceivers[0].direction).toBe('sendonly')
    expect(pc.transceivers[1].direction).toBe('sendonly')
    expect(pc.transceivers[2].direction).toBe('recvonly')
    expect(pc.transceivers[0].sender.track).toBe(mics[0])
    expect(client.status).toBe('connecting')
    pc.state('connected')
    expect(client.status).toBe('connected')
  })

  it('without a microphone still joins, muted, to listen', async () => {
    micFails = true
    const pc = await joined()

    expect(last('call_join').muted).toBe(true)
    expect(client.error).not.toBe('')
    expect(pc.transceivers[0].sender.track).toBe(null)
  })

  it('leaving while the mic is being opened sends no join and stops the mic', async () => {
    micGate = gate()
    const joining = client.join('7')

    client.leave()
    micGate.open()
    await joining
    expect(of('call_join')).toHaveLength(0)
    expect(mics[0].stop).toHaveBeenCalled()
    expect(client.status).toBe('idle')
  })

  it('joining the same call twice is one join', async () => {
    await client.join('7')
    await client.join('7')
    expect(of('call_join')).toHaveLength(1)
  })

  it('a join elsewhere leaves the first call', async () => {
    const pc = await joined('7', '10')

    await client.join('8')
    expect(pc.closed).toBe(true)
    expect(last('call_leave')).toEqual({ type: 'call_leave', session: '10' })
    expect(last('call_join').channel_id).toBe('8')
  })
})

// the races this design has to survive
describe('late things are dropped', () => {
  it('an offer for an older join is not answered, and its seat is given back', async () => {
    await client.join('7')
    const oldRef = last('call_join').ref

    client.socketBack() // joins again with a new ref
    client.handle({ type: 'call.offer', channel_id: '7', ref: oldRef, session: '10', sdp: 'old' })
    await flush()
    expect(pcs).toHaveLength(0)
    expect(of('call_answer')).toHaveLength(0)
    expect(last('call_leave')).toEqual({ type: 'call_leave', session: '10' })
  })

  // the server joined me as muted, and I unmuted before there was a session to say it on
  it('unmuting before the offer comes still reaches the server', async () => {
    await joined()
    await client.toggleMute()
    client.socketBack()
    expect(last('call_join').muted).toBe(true)
    await client.toggleMute()
    expect(client.muted).toBe(false)
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    expect(last('call_mute')).toEqual({ type: 'call_mute', session: '11', muted: false })
    expect(pcs.at(-1)!.transceivers[0].sender.track).toBe(mics[0])
  })

  it('an offer after leaving is not answered', async () => {
    await client.join('7')
    const ref = last('call_join').ref

    client.leave()
    client.handle({ type: 'call.offer', channel_id: '7', ref, session: '10', sdp: 'old' })
    await flush()
    expect(pcs).toHaveLength(0)
    expect(last('call_leave')).toEqual({ type: 'call_leave', session: '10' })
  })

  it('leaving in the middle of an answer sends nothing more', async () => {
    await client.join('7')
    nextRemoteGate = gate()
    const held = nextRemoteGate

    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '10',
      sdp: 'o',
    })
    await flush()
    client.leave()
    held.open()
    await flush()
    expect(of('call_answer')).toHaveLength(0)
    expect(pcs[0].closed).toBe(true)
  })

  it('a reconnect in the middle of an answer drops the old answer', async () => {
    await client.join('7')
    nextRemoteGate = gate()
    const held = nextRemoteGate

    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '10',
      sdp: 'o',
    })
    await flush()
    client.socketBack()
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    held.open()
    await flush()
    expect(of('call_answer').map((f) => f.session)).toEqual(['11'])
  })

  it('call.ended of an older session changes nothing', async () => {
    await joined('7', '10')
    client.handle({ type: 'call.ended', channel_id: '7', session: '9', reason: 'replaced' })
    expect(client.channel).toBe('7')
  })

  it('events of a closed connection are ignored', async () => {
    const pc = await joined()

    client.socketBack()
    const before = client.status

    pc.connectionState = 'failed'
    expect(pc.onconnectionstatechange).toBe(null)
    expect(client.status).toBe(before)
  })
})

describe('when things break', () => {
  it('a failed connection joins again with a growing wait, and gives up', async () => {
    await joined('7', '10')

    for (let i = 0; i < 5; i++) {
      pcs.at(-1)!.state('failed')
      expect(client.status).toBe('reconnecting')
      const t = timers.pop()!

      expect(t.ms).toBe(Math.min(8000, 1000 * 2 ** i))
      t.f()
      client.handle({
        type: 'call.offer',
        channel_id: '7',
        ref: last('call_join').ref,
        session: `${11 + i}`,
        sdp: 'o',
      })
      await flush()
    }

    pcs.at(-1)!.state('failed')
    expect(client.status).toBe('idle')
    expect(client.error).toMatch(/media port/)
    expect(mics[0].stop).toHaveBeenCalled()
  })

  it('a success resets the tries', async () => {
    const pc = await joined()

    pc.state('failed')
    timers.pop()!.f()
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    pcs.at(-1)!.state('connected')
    pcs.at(-1)!.state('failed')
    expect(timers.pop()!.ms).toBe(1000)
  })

  it('a retry waiting when the user leaves does not join', async () => {
    const pc = await joined()

    pc.state('failed')
    const t = timers.pop()!

    client.leave()
    const joins = of('call_join').length

    t.f()
    expect(of('call_join')).toHaveLength(joins)
  })

  it('the server saying failed joins again; another reason ends the call and says why', async () => {
    await joined('7', '10')
    client.handle({ type: 'call.ended', channel_id: '7', session: '10', reason: 'failed' })
    expect(client.status).toBe('reconnecting')
    timers.pop()!.f()
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    client.handle({ type: 'call.ended', channel_id: '7', session: '11', reason: 'idle' })
    expect(client.status).toBe('idle')
    expect(client.error).toMatch(/30 minutes/)
  })

  it('too_fast tries the join again; other errors end it', async () => {
    await client.join('7')
    client.handle({ type: 'call.error', ref: last('call_join').ref, code: 'too_fast' })
    expect(timers).toHaveLength(1)
    timers.pop()!.f()
    expect(of('call_join')).toHaveLength(2)
    client.handle({ type: 'call.error', ref: 'not mine', code: 'full' })
    expect(client.channel).toBe('7')
    client.handle({ type: 'call.error', ref: last('call_join').ref, code: 'full' })
    expect(client.channel).toBe(undefined)
    expect(client.error).toMatch(/full/)
  })

  it('a failed negotiation retries', async () => {
    await client.join('7')
    nextRemoteGate = { promise: Promise.reject(new Error('bad sdp')), open: () => {} }
    nextRemoteGate.promise.catch(() => {})
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '10',
      sdp: 'o',
    })
    await flush()
    expect(client.status).toBe('reconnecting')
    expect(pcs[0].closed).toBe(true)
  })

  it('after the socket is back the same call is joined on a new connection', async () => {
    const pc = await joined()

    client.socketBack()
    expect(pc.closed).toBe(true)
    expect(client.status).toBe('reconnecting')
    expect(of('call_join')).toHaveLength(2)
    expect(mics).toHaveLength(1) // the mic stays open
  })

  it('after a long time away the call is over and the mic closes', async () => {
    const pc = await joined()

    clock = 1_000
    client.socketLost()
    clock = 21_000
    client.socketLost() // a second drop does not restart the clock
    clock = 22_000
    client.socketBack()
    expect(pc.closed).toBe(true)
    expect(of('call_join')).toHaveLength(1)
    expect(client.channel).toBe(undefined)
    expect(mics[0].stop).toHaveBeenCalled()
    expect(client.error).toMatch(/lost the connection/)
  })

  it('a socket that never comes back still closes the mic at the deadline', async () => {
    const pc = await joined()

    clock = 1_000
    client.socketLost()
    const t = timers.find((t) => t.ms === 20_000)!

    clock = 21_000
    t.f()
    expect(pc.closed).toBe(true)
    expect(client.channel).toBe(undefined)
    expect(mics[0].stop).toHaveBeenCalled()
    expect(client.error).toMatch(/lost the connection/)
  })

  it('the deadline of an earlier drop does nothing', async () => {
    await joined()

    clock = 1_000
    client.socketLost()
    const t = timers.find((t) => t.ms === 20_000)!

    client.socketBack()
    clock = 2_000
    client.socketLost()
    t.f()
    expect(client.channel).toBe('7')
    expect(mics[0].stop).not.toHaveBeenCalled()
  })

  it('a short drop joins again', async () => {
    await joined()
    clock = 1_000
    client.socketLost()
    clock = 5_000
    client.socketBack()
    expect(of('call_join')).toHaveLength(2)
    expect(client.channel).toBe('7')
  })

  it('a waiting retry does nothing once a newer join went out', async () => {
    const pc = await joined()

    pc.state('failed')
    const t = timers.pop()!

    client.socketBack()
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    const joins = of('call_join').length

    t.f()
    expect(of('call_join')).toHaveLength(joins)
  })

  it('a mic refused after leaving changes nothing', async () => {
    micGate = gate()
    micFails = true
    const joining = client.join('7')

    client.leave()
    micGate.open()
    await joining
    expect(client.error).toBe('')
    expect(client.muted).toBe(false)
  })

  it('a socket coming back with no call does nothing', () => {
    client.socketBack()
    expect(frames).toHaveLength(0)
  })
})

describe('muting', () => {
  it('takes the mic off the sender and says so', async () => {
    const pc = await joined()

    await client.toggleMute()
    expect(pc.transceivers[0].sender.track).toBe(null)
    expect(last('call_mute')).toEqual({ type: 'call_mute', session: '10', muted: true })
    await client.toggleMute()
    expect(pc.transceivers[0].sender.track).toBe(mics[0])
    expect(mics).toHaveLength(1)
  })

  it('a muted reconnect stays muted', async () => {
    await joined()
    await client.toggleMute()
    client.socketBack()
    expect(last('call_join').muted).toBe(true)
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    expect(pcs.at(-1)!.transceivers[0].sender.track).toBe(null)
  })

  it('a mute still on its way when the connection is replaced says nothing to the new one', async () => {
    const pc = await joined()
    let done = () => {}

    pc.transceivers[0].sender.replaceTrack = vi.fn(
      () => new Promise<void>((resolve) => (done = resolve)),
    )
    const muting = client.toggleMute()

    client.socketBack()
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    await client.toggleMute() // unmuted on the new connection
    done()
    await muting
    expect(last('call_mute')).toEqual({ type: 'call_mute', session: '11', muted: false })
    expect(pcs.at(-1)!.transceivers[0].sender.track).toBe(mics[0])
  })

  it('unmuting with no mic asks for it, and stays muted if that fails', async () => {
    micFails = true
    const pc = await joined()

    await client.toggleMute()
    expect(client.muted).toBe(true)
    micFails = false
    await client.toggleMute()
    expect(client.muted).toBe(false)
    expect(pc.transceivers[0].sender.track).toBe(mics[0])
  })

  it('two unmutes at once leave one mic open', async () => {
    micFails = true
    await joined()
    micFails = false
    micGate = gate()
    const first = client.toggleMute()
    const second = client.toggleMute()

    micGate.open()
    await Promise.all([first, second])
    expect(mics).toHaveLength(2)
    expect(mics.filter((m) => m.stop.mock.calls.length === 0)).toHaveLength(1)
  })

  it('a mic that stops counts as muted, and tells the server', async () => {
    await joined()
    mics[0].onended!()
    expect(client.muted).toBe(true)
    expect(client.error).toMatch(/microphone/)
    expect(last('call_mute')).toEqual({ type: 'call_mute', session: '10', muted: true })
  })

  it('does nothing out of a call', async () => {
    await client.toggleMute()
    expect(frames).toHaveLength(0)
  })
})

describe('sharing', () => {
  const seat = (sharer?: string) =>
    client.handle({
      type: 'call.updated',
      channel_id: '7',
      users: [{ id: '1', muted: false }],
      sharer,
    })

  it('asks for the seat after the picker, and sends only when it has it', async () => {
    const pc = await joined()

    await client.startShare()
    expect(screens[0].contentHint).toBe('detail')
    expect(last('call_share')).toEqual({ type: 'call_share', session: '10', on: true })
    expect(pc.transceivers[1].sender.track).toBe(null)
    seat('1')
    await flush()
    expect(pc.transceivers[1].sender.track).toBe(screens[0])
    expect(pc.transceivers[1].sender.params.encodings[0]).toEqual({
      maxBitrate: 1_000_000,
      maxFramerate: 5,
    })
    expect(client.sharing).toBe(true)
  })

  it('a track that cannot go out ends the share and gives the seat back', async () => {
    const pc = await joined()

    pc.transceivers[1].sender.replaceTrack = vi.fn(async () => {
      throw new Error('no')
    })
    await client.startShare()
    seat('1')
    await flush()
    expect(client.sharing).toBe(false)
    expect(screens[0].stop).toHaveBeenCalled()
    expect(last('call_share')).toEqual({ type: 'call_share', session: '10', on: false })
    expect(client.error).toBe('Could not share the screen.')
  })

  it('a track refused by a connection already replaced leaves the share alone', async () => {
    const pc = await joined()
    let refuse = (_: Error) => {}

    pc.transceivers[1].sender.replaceTrack = vi.fn(
      () => new Promise<void>((_, reject) => (refuse = reject)),
    )
    await client.startShare()
    seat('1')
    await flush()
    client.socketBack()
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    frames.length = 0
    refuse(new Error('closed'))
    await flush()
    expect(screens[0].stop).not.toHaveBeenCalled()
    expect(of('call_share')).toEqual([])
    expect(client.error).toBe('')
  })

  it('limits that cannot be set leave the share on', async () => {
    const pc = await joined()

    pc.transceivers[1].sender.setParameters = vi.fn(async () => {
      throw new Error('no')
    })
    await client.startShare()
    seat('1')
    await flush()
    expect(client.sharing).toBe(true)
    expect(pc.transceivers[1].sender.track).toBe(screens[0])
  })

  it('a cancelled picker asks for nothing', async () => {
    await joined()
    screenFails = true
    await client.startShare()
    expect(of('call_share')).toHaveLength(0)
  })

  it('ending the share before the seat came gives the seat back', async () => {
    await joined()
    await client.startShare()
    screens[0].onended!()
    expect(last('call_share')).toEqual({ type: 'call_share', session: '10', on: false })
  })

  it('with the socket gone an update does not touch the share', async () => {
    await joined()
    await client.startShare()
    seat('1')
    await flush()
    clock = 1_000
    client.socketLost()
    seat(undefined)
    expect(client.sharing).toBe(true)
    expect(screens[0].stop).not.toHaveBeenCalled()
    expect(Object.keys(client.calls)).toEqual(['7']) // the list still follows
  })

  it('catching up the list does not touch the share', async () => {
    await joined()
    await client.startShare()
    seat('1')
    await flush()
    client.noteCall({ channel_id: '7', users: [{ id: '1', muted: false }] })
    expect(client.sharing).toBe(true)
    expect(screens[0].stop).not.toHaveBeenCalled()
  })

  it('an old event naming me with no screen gives the seat back', async () => {
    await joined()
    seat('1')
    expect(last('call_share')).toEqual({ type: 'call_share', session: '10', on: false })
  })

  it('someone else on the seat stops my screen', async () => {
    await joined()
    await client.startShare()
    client.handle({ type: 'call.error', ref: '10', code: 'share_taken' })
    expect(screens[0].stop).toHaveBeenCalled()
    expect(client.error).toMatch(/sharing/)
  })

  it('the browser ending the share stops it and frees the seat', async () => {
    const pc = await joined()

    await client.startShare()
    seat('1')
    await flush()
    screens[0].onended!()
    expect(last('call_share')).toEqual({ type: 'call_share', session: '10', on: false })
    await flush()
    expect(pc.transceivers[1].sender.track).toBe(null)
    expect(client.sharing).toBe(false)
  })

  it('losing the seat stops the screen', async () => {
    await joined()
    await client.startShare()
    seat('1')
    await flush()
    seat('2')
    expect(screens[0].stop).toHaveBeenCalled()
    expect(client.sharing).toBe(false)
  })

  it('goes on after a reconnect by asking for the seat again', async () => {
    await joined()
    await client.startShare()
    seat('1')
    await flush()
    client.socketBack()
    expect(client.sharing).toBe(false)
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    expect(last('call_share')).toEqual({ type: 'call_share', session: '11', on: true })
    seat('1')
    await flush()
    expect(pcs.at(-1)!.transceivers[1].sender.track).toBe(screens[0])
    expect(screens[0].stop).not.toHaveBeenCalled()
  })

  it('leaving stops the screen and the mic', async () => {
    await joined()
    await client.startShare()
    client.leave()
    expect(screens[0].stop).toHaveBeenCalled()
    expect(mics[0].stop).toHaveBeenCalled()
  })
})

describe('stats', () => {
  const tick = async () => {
    await statsTimers.shift()!.f()
    await flush()
  }

  it('reports every so often on the session, the browser only once', async () => {
    await joined()
    await tick()
    expect(last('call_stats')).toMatchObject({
      session: '10',
      stats: { status: 'connecting', nettype: '4g', ua: 'test browser', muted: false },
    })
    await tick()
    expect((last('call_stats') as unknown as { stats: { ua?: string } }).stats.ua).toBeUndefined()
  })

  it('what happened goes out once, and waits while the socket is gone', async () => {
    await joined()
    clock = 5000
    client.socketLost()
    await tick()
    expect(of('call_stats')).toHaveLength(0)
    expect(statsTimers).toHaveLength(1)
    client.socketBack()
    client.handle({
      type: 'call.offer',
      channel_id: '7',
      ref: last('call_join').ref,
      session: '11',
      sdp: 'o',
    })
    await flush()
    await tick() // the old connection's timer ends without a frame
    await tick()
    const { stats } = last('call_stats') as unknown as { stats: { events: string } }

    expect(stats.events).toContain('socket_lost@')
    expect(stats.events).toContain('socket_back@')
    await tick()
    expect(
      (last('call_stats') as unknown as { stats: { events?: string } }).stats.events,
    ).toBeUndefined()
  })

  it('a stopped mic is noted', async () => {
    await joined()
    mics[0].onended!()
    await tick()
    const { stats } = last('call_stats') as unknown as { stats: { events: string } }

    expect(stats.events).toContain('mic_stopped@')
  })

  it('the last notes go with the leave, and do not stay for the next call', async () => {
    await joined()
    mics[0].onended!()
    client.leave()
    const leave = last('call_leave') as unknown as { stats: { events: string } }

    expect(leave.stats.events).toContain('mic_stopped@')
    await joined('8', '20')
    statsTimers.shift()
    await tick()
    const { stats } = last('call_stats') as unknown as { stats: { events?: string } }

    expect(stats.events).toBeUndefined()
  })

  it('a socket going up and down outside a call notes nothing', async () => {
    clock = 5000
    client.socketLost()
    client.socketBack()
    await joined()
    await tick()
    const { stats } = last('call_stats') as unknown as { stats: { events?: string } }

    expect(stats.events).toBeUndefined()
  })

  it('stops with its connection', async () => {
    await joined()
    client.leave()
    await tick()
    expect(of('call_stats')).toHaveLength(0)
    expect(statsTimers).toHaveLength(0)
  })
})

describe('what shows', () => {
  it('sorts incoming tracks into voices and the screen, and drops them with the connection', async () => {
    const pc = await joined()

    pc.track('2')
    pc.track('3')
    pc.track('5')
    expect(client.voices).toHaveLength(2)
    expect(client.screenStream).not.toBe(null)
    client.socketBack()
    expect(client.voices).toHaveLength(0)
    expect(client.screenStream).toBe(null)
  })

  it('keeps the list of calls', () => {
    client.setCalls([{ channel_id: '7', users: [{ id: '2', muted: false }] }])
    client.handle({ type: 'call.updated', channel_id: '8', users: [{ id: '3', muted: true }] })
    expect(Object.keys(client.calls)).toEqual(['7', '8'])
    client.handle({ type: 'call.updated', channel_id: '7', users: [] })
    expect(Object.keys(client.calls)).toEqual(['8'])
  })

  it('shows speakers of my call only', async () => {
    await joined()
    client.handle({ type: 'call.speakers', channel_id: '8', user_ids: ['9'] })
    expect(client.speaking).toEqual([])
    client.handle({ type: 'call.speakers', channel_id: '7', user_ids: ['2'] })
    expect(client.speaking).toEqual(['2'])
  })
})

describe('the people of a call', () => {
  it('puts who talks first, then the screen, then the rest, muted last', () => {
    const u = (id: string, muted = false) => ({ id, muted })
    const list = [u('1', true), u('2'), u('3'), u('4'), u('5', true)]

    expect(callOrder(list, ['4'], '3').map((x) => x.id)).toEqual(['4', '3', '2', '1', '5'])
    // someone muted can still be the one who was talking a moment ago
    expect(callOrder(list, ['1'], undefined).map((x) => x.id)).toEqual(['1', '2', '3', '4', '5'])
  })
})

describe('after a call ended', () => {
  it('offers to try again only where that can work', () => {
    expect(againLabel('The call ended because nobody spoke for 30 minutes.')).toBe('Join again')
    expect(againLabel('You lost the connection and left the call.')).toBe('Join again')
    expect(againLabel('Could not start the call.')).toBe('Try again')
    expect(againLabel('This call is full.')).toBe('')
    expect(againLabel('You cannot join this call.')).toBe('')
    expect(againLabel('You left this conversation, so the call ended.')).toBe('')
  })
})

describe('changing the microphone', () => {
  it('sends the new one and stops the old one', async () => {
    const pc = await joined()

    await client.changeMic()
    expect(mics[0].stop).toHaveBeenCalled()
    expect(pc.transceivers[0].sender.track).toBe(mics[1])
  })

  it('while muted sends nothing until unmuted', async () => {
    const pc = await joined()

    await client.toggleMute()
    await client.changeMic()
    expect(pc.transceivers[0].sender.track).toBe(null)
    await client.toggleMute()
    expect(pc.transceivers[0].sender.track).toBe(mics[1])
  })

  it('keeps the one in use when the new one does not open', async () => {
    const pc = await joined()

    micFails = true
    await client.changeMic()
    expect(mics[0].stop).not.toHaveBeenCalled()
    expect(pc.transceivers[0].sender.track).toBe(mics[0])
  })

  it('leaving while it opens stops the new one', async () => {
    await joined()
    micGate = gate()
    const changing = client.changeMic()

    client.leave()
    micGate.open()
    await changing
    expect(mics[1].stop).toHaveBeenCalled()
  })
})

describe('a share that did not work', () => {
  it('says so for a while, and a newer note stays', async () => {
    await joined()
    await client.startShare()
    client.handle({ type: 'call.error', ref: '10', code: 'share_taken' })
    expect(client.error).toBe('Someone else is sharing their screen.')
    timers.at(-1)!.f()
    expect(client.error).toBe('')

    await client.startShare()
    client.handle({ type: 'call.error', ref: '10', code: 'share_taken' })
    const clear = timers.at(-1)!

    client.error = 'The microphone stopped.'
    clear.f()
    expect(client.error).toBe('The microphone stopped.')
  })
})
