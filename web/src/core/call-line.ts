// The line the server writes in a conversation when a call starts and ends. It has
// no text: the words are made here, from who reads it.
import type { CallLine } from './types'

function minutes(seconds: number): string {
  if (seconds < 60) return 'less than a minute'

  const total = Math.round(seconds / 60)
  const h = Math.floor(total / 60)
  const m = total % 60
  const part = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`

  if (!h) return part(m, 'minute')

  return m ? `${part(h, 'hour')} ${part(m, 'minute')}` : part(h, 'hour')
}

export function callLineText(
  c: CallLine,
  me: string,
  nameOf: (id: string) => string,
  other: string | undefined, // the other person of a dm of two
  time: string,
): string {
  const mine = c.by === me

  if (c.event === 'started') {
    return `${mine ? 'You' : nameOf(c.by)} started a call · ${time}`
  }

  if (c.missed) {
    return mine && other
      ? `${nameOf(other)} did not answer · ${time}`
      : `Missed call from ${nameOf(c.by)} · ${time}`
  }

  const length = minutes(c.seconds ?? 0)

  // in a dm of two it is clear who was there
  if (other) return `Call ended · ${length}`

  const people = c.people ?? 0

  return `Call ended · ${length}, ${people} ${people === 1 ? 'person' : 'people'}`
}

// A line is no news for someone who has read everything, unless it says they
// missed a call.
export function lineIsNews(c: CallLine, me: string | undefined): boolean {
  return !!c.missed && c.by !== me
}
