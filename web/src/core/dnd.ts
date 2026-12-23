// What a user's do not disturb means right now.
import type { DND } from './types'

// ponytail: copies chat-pro's 25/5, the server only sends since; a phase end from the server would keep the rule in one place
const QUIET = 25 * 60_000
const BREAK = 5 * 60_000

export interface DndNow {
  focus: boolean // with breaks; false also when the license for them ended
  lost: boolean // focus was on, but the license for it ended
  quiet: boolean // nothing notifies now
  until: Date | null // null lasts until it is turned off
  phaseEnd: Date | null // when this quiet stretch or break ends, in focus
  progress: number // how far this stretch or break is, 0 to 1
}

export function dndNow(d: DND | null | undefined, licensed: boolean, now: number): DndNow | null {
  if (!d) return null

  const until = d.until ? new Date(d.until) : null

  if (until && until.getTime() <= now) return null

  if (d.mode !== 'focus' || !licensed) {
    return { focus: false, lost: d.mode !== '', quiet: true, until, phaseEnd: null, progress: 0 }
  }

  const round = Math.max(0, now - new Date(d.since).getTime()) % (QUIET + BREAK)
  const quiet = round < QUIET

  return {
    focus: true,
    lost: false,
    quiet,
    until,
    phaseEnd: new Date(now - round + (quiet ? QUIET : QUIET + BREAK)),
    progress: quiet ? round / QUIET : (round - QUIET) / BREAK,
  }
}
