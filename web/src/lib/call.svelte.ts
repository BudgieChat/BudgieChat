// The call of this tab, for the components: core's Calls, read through s().
import * as core from '@budgiechat/core'
import type { CallInfo, CallState } from '@budgiechat/core'
import { ask } from './confirm.svelte'
import { client as app, s } from './client.svelte'
import { devices, saveDevices } from './platform.svelte'
import { channelTitle } from './state.svelte'

export { devices, loadDevices, canPickSpeaker } from './platform.svelte'

const calls = app.calls
// the call client itself: join, leave, mute, share
export const client = calls.client

const keys = [
  'enabled',
  'status',
  'channel',
  'muted',
  'sharing',
  'error',
  'calls',
  'speaking',
  'dismissed',
  'last',
  'screenHidden',
] as const
export const call = Object.defineProperties(
  {},
  Object.fromEntries(keys.map((k) => [k, { get: () => s().call[k], enumerable: true }])),
) as Readonly<Pick<CallState, (typeof keys)[number]>>

// streams are not state to look into, only to hand to media elements
export const voices = () => s().call.voices as MediaStream[]
export const sharedScreen = () => s().call.screen as MediaStream | null
export const canShare = () => !!navigator.mediaDevices?.getDisplayMedia

// The call I am in, and whose screen I am watching.
export const here = () => core.here(s())
export const watchedSharer = () => core.watchedSharer(s())
export const callName = (id: string) =>
  s().channels[id] ? channelTitle(s().channels[id]) : 'the call'

// dm calls I am not in and have not waved away
export const ringing = () => core.ringing(s())
export const callerText = (c: CallInfo) => core.callerText(s(), c)

export const hideScreen = (hidden: boolean) => calls.hideScreen(hidden)
export const dismiss = (id: string) => calls.dismiss(id)
export const clearError = () => calls.clearError()

// a click on another call's Join should not silently end the one I am in
export async function joinCall(id: string) {
  const now = s().call.channel
  if (
    now &&
    calls.inOtherCall(id) &&
    !(await ask(
      `Leave the call in ${callName(now)}?`,
      'You can be in one call at a time. Joining this one takes you out of that one.',
      'Leave and join',
      { cancel: 'Stay', calm: true },
    ))
  ) {
    return
  }
  calls.join(id)
}

// A media element takes a stream through a property, so an action sets it.
export function media(el: HTMLMediaElement, stream: MediaStream | null) {
  const set = (st: MediaStream | null) => {
    el.srcObject = st
    el.play?.()?.catch((e: Error) => {
      if (e.name === 'NotAllowedError') client.note('play_blocked')
    })
  }
  set(stream)
  return { update: set }
}

export function pickMic(id: string) {
  devices.mic = id
  saveDevices()
  void client.changeMic()
}

export function pickSpeaker(id: string) {
  devices.speaker = id
  saveDevices()
}

// the page goes away: tell the server now instead of leaving people with a silent peer
export function watchPageExit() {
  addEventListener('pagehide', () => {
    if (client.channel) client.leave()
  })
  document.addEventListener('visibilitychange', () => {
    if (client.channel) client.note(document.hidden ? 'hidden' : 'visible')
  })
  navigator.mediaDevices?.addEventListener?.('devicechange', () => {
    if (client.channel) client.note('device_change')
  })
}
