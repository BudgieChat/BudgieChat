import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Calls } from '../../src/core/calls'
import { ringing, ringsLoud } from '../../src/core/selectors'
import { emptyState, type AppState } from '../../src/core/state'
import { createStore } from '../../src/core/store'
import type { Channel, Me } from '../../src/core/types'

type Answer = { enabled: boolean; calls: { channel_id: string; users: unknown[] }[] }
const callIn7 = { channel_id: '7', users: [{ id: '2', muted: false }] }

// each GET /calls waits until the test answers it
let answers: ((a: Answer) => void)[]
const api = { calls: vi.fn() }

function setup() {
  const store = createStore<AppState>({
    ...emptyState(),
    me: { id: '1' } as Me,
    channels: { '7': { kind: 'dm' } as Channel },
  })

  return { store, calls: new Calls({ api: api as never, store, send: vi.fn() }) }
}

beforeEach(() => {
  answers = []
  api.calls.mockImplementation(() => new Promise((resolve) => answers.push(resolve as never)))
})

describe('a dm call', () => {
  it('rings until I am in it, stays quiet after I leave, and the next one rings', () => {
    const { store, calls } = setup()
    const update = (...ids: string[]) =>
      calls.event({
        type: 'call.updated',
        channel_id: '7',
        users: ids.map((id) => ({ id, muted: false })),
      })

    update('2')
    expect(ringing(store.get()).map((c) => c.channel_id)).toEqual(['7'])

    update('1', '2')
    expect(ringing(store.get())).toEqual([])

    // I hung up and the other one has not yet
    update('2')
    expect(ringing(store.get())).toEqual([])
    expect(store.get().call.calls['7']).toBeDefined()

    update()
    update('2')
    expect(ringing(store.get()).map((c) => c.channel_id)).toEqual(['7'])

    calls.dismiss('7')
    expect(ringing(store.get())).toEqual([])
  })

  it('rings out loud only out of any call and outside quiet dnd', () => {
    const { store, calls } = setup()

    calls.event({ type: 'call.updated', channel_id: '7', users: [{ id: '2', muted: false }] })
    expect(ringsLoud(store.get(), false)).toBe(true)
    expect(ringsLoud(store.get(), true)).toBe(false)

    // in another call: the card shows, the sound does not
    store.set({ call: { ...store.get().call, channel: '9' } })
    expect(ringing(store.get())).toHaveLength(1)
    expect(ringsLoud(store.get(), false)).toBe(false)
  })
})

describe('the note of a call that ended', () => {
  it('goes when the user closes it', () => {
    const { store, calls } = setup()

    calls.client.error = 'This call is full.'
    store.set({ call: { ...store.get().call, error: 'This call is full.' } })
    calls.clearError()
    expect(calls.client.error).toBe('')
    expect(store.get().call.error).toBe('')
  })
})

describe('reconnects on top of each other', () => {
  it('the newer one keeps its buffer, and an older answer changes nothing', async () => {
    const { store, calls } = setup()
    const first = calls.reconnected()
    const second = calls.reconnected()

    answers[0]({ enabled: true, calls: [{ channel_id: '9', users: callIn7.users }] })
    await first
    expect(store.get().call.calls['9']).toBeUndefined()

    // the call ends while the newer list is on its way, and the list does not know yet
    calls.event({ type: 'call.updated', channel_id: '7', users: [] })
    answers[1]({ enabled: true, calls: [callIn7, { channel_id: '8', users: callIn7.users }] })
    await second
    expect(store.get().call.calls['7']).toBeUndefined()
    expect(store.get().call.calls['8']).toBeDefined()
  })
})
