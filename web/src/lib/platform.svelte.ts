// What the browser gives core: the network, storage, libsodium, idle time and WebRTC.
import {
  SCREEN_CONSTRAINTS,
  type CallPlatform,
  type KeyValueStore,
  type Lifecycle,
  type Platform,
  type SocketLike,
  type Sodium,
  type TrackLike,
} from '@budgiechat/core'
import { notifier } from './notify.svelte'

// One account per browser: the scope core passes is not needed, so the keys keep
// the names they always had (budgie.xw.keys.<id> and so on).
const local: KeyValueStore = {
  get: (k) => localStorage.getItem(k),
  set: (k, v) => localStorage.setItem(k, v),
  remove: (k) => localStorage.removeItem(k),
  keys: () => Object.keys(localStorage),
}

// --- idle time and focus ---

let lastInput = Date.now()
const focusedNow = () => !document.hidden && document.hasFocus()

const lifecycle: Lifecycle = {
  activity: () => ({ idle_s: Math.floor((Date.now() - lastInput) / 1000), locked: false }),
  focused: focusedNow,
  onChange(f) {
    const onInput = () => {
      const idle = Date.now() - lastInput
      lastInput = Date.now()
      if (idle > 60_000) f() // back from a break: be online now, not in 30 s
    }
    const inputs = ['keydown', 'pointerdown', 'pointermove', 'wheel', 'touchstart']
    const changes = ['focus', 'blur', 'visibilitychange']
    for (const t of inputs) addEventListener(t, onInput, { passive: true })
    for (const t of changes) addEventListener(t, f)
    return () => {
      for (const t of inputs) removeEventListener(t, onInput)
      for (const t of changes) removeEventListener(t, f)
    }
  },
}

// --- microphone and speaker ---

const DEVICES_KEY = 'budgie.callDevices'
export const canPickSpeaker =
  typeof HTMLMediaElement !== 'undefined' && 'setSinkId' in HTMLMediaElement.prototype

function savedDevices(): { mic?: string; speaker?: string } {
  try {
    return JSON.parse(localStorage.getItem(DEVICES_KEY) ?? '{}')
  } catch {
    return {}
  }
}

export const devices = $state({
  mics: [] as MediaDeviceInfo[],
  speakers: [] as MediaDeviceInfo[],
  ...savedDevices(),
})

export function saveDevices() {
  try {
    localStorage.setItem(
      DEVICES_KEY,
      JSON.stringify({ mic: devices.mic, speaker: devices.speaker }),
    )
  } catch {
    // private mode: the browser's own choice next time
  }
}

export async function loadDevices() {
  const all = (await navigator.mediaDevices?.enumerateDevices?.()) ?? []
  // no names until the microphone is allowed, and then there is nothing to pick from
  devices.mics = all.filter((d) => d.kind === 'audioinput' && d.label)
  devices.speakers = canPickSpeaker ? all.filter((d) => d.kind === 'audiooutput' && d.label) : []
}

const call: CallPlatform = {
  openMic: async () => {
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        deviceId: devices.mic,
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
      },
    })
    // the browser's types are wider than core's: a constraint may be a string
    return stream.getAudioTracks()[0] as unknown as TrackLike
  },
  openScreen: async () => {
    const stream = await navigator.mediaDevices.getDisplayMedia(SCREEN_CONSTRAINTS)
    return stream.getVideoTracks()[0] as unknown as TrackLike
  },
  newConnection: () => new RTCPeerConnection(),
  newStream: (track) => new MediaStream([track as MediaStreamTrack]),
  context: () => ({
    hidden: document.hidden,
    // only some browsers have this
    nettype: (navigator as unknown as { connection?: { effectiveType?: string } }).connection
      ?.effectiveType,
    ua: navigator.userAgent,
  }),
}

export const platform: Platform = {
  // the page's own host, ws or wss like the page
  openSocket: (url) => {
    const u = new URL(url, location.href)
    u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:'
    return new WebSocket(u) as unknown as SocketLike
  },
  storage: () => local,
  secureStorage: () => local,
  // about 190 KB gzip: it loads the first time a password is typed
  sodium: async () => {
    const sodium = (await import('libsodium-wrappers-sumo')).default
    await sodium.ready
    return sodium as unknown as Sodium
  },
  randomBytes: (n) => crypto.getRandomValues(new Uint8Array(n)),
  // the browser sets Content-Length for a FormData body, which uploads need
  form: (file) => {
    const form = new FormData()
    // a File or Blob from the page, or the bytes of an encrypted file
    const data = file.data instanceof Blob ? file.data : (file.data as BlobPart)
    form.append('file', new Blob([data], { type: file.mime }), file.name)
    return form
  },
  notify: notifier,
  lifecycle,
  call,
}
