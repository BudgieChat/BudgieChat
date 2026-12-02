// The ring of a dm call. Made here, so there is no sound file to ship.
import { RING_SECONDS } from '@budgiechat/core'

const TONE_SECONDS = 1
const PAUSE_SECONDS = 2
const VOLUME = 0.12

let ctx: AudioContext | undefined
let source: AudioBufferSourceNode | undefined

function ringBuffer(c: AudioContext): AudioBuffer {
  const rate = c.sampleRate
  const buffer = c.createBuffer(1, (TONE_SECONDS + PAUSE_SECONDS) * rate, rate)
  const data = buffer.getChannelData(0)
  for (let i = 0; i < TONE_SECONDS * rate; i++) {
    const t = i / rate
    // short fades, or the tone clicks
    const fade = Math.min(1, t / 0.02, (TONE_SECONDS - t) / 0.02)
    data[i] = fade * 0.5 * (Math.sin(2 * Math.PI * 440 * t) + Math.sin(2 * Math.PI * 480 * t))
  }
  return buffer
}

// A browser stays silent until the page has been clicked once; the card still shows.
export function startRing() {
  if (source) return
  ctx ??= new AudioContext()
  void ctx.resume()
  source = ctx.createBufferSource()
  source.buffer = ringBuffer(ctx)
  source.loop = true
  const gain = ctx.createGain()
  gain.gain.value = VOLUME
  source.connect(gain).connect(ctx.destination)
  source.start()
  source.stop(ctx.currentTime + RING_SECONDS)
}

export function stopRing() {
  source?.stop()
  source = undefined
}
