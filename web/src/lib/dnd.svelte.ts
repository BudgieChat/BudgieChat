// Do not disturb on this page: the clock it moves by. The rules are core's.
import { client, s } from './client.svelte'

export { whenText, PLAIN_TIMES, FOCUS_TIMES, type DndTime } from '@budgiechat/core'

// its icons live here, so one line changes them everywhere
export const DND_ICON = 'dash-circle'
export const DND_ICON_ON = 'dash-circle-fill'

const ticking = $state({ now: Date.now() })

export function watchClock() {
  const timer = setInterval(() => (ticking.now = Date.now()), 15_000)
  return () => clearInterval(timer)
}

export const now = () => ticking.now

const st = client.state

// none: a server without the Pro module has no such choice. pro: it needs a license.
export const focusChoice = () => (s(), st.focusChoice())
export const dndOf = (userId: string | undefined) => (s(), st.dndOf(userId, ticking.now))
export const myDnd = () => (s(), st.myDnd(ticking.now))
export const quietNow = (userId: string) => !!dndOf(userId)?.quiet
export const minutesTo = (d: Date) => Math.max(1, Math.ceil((d.getTime() - ticking.now) / 60_000))

export const startDnd = (until: Date | null, focus: boolean) => st.startDnd(until, focus)
export const endDnd = () => st.endDnd()

// how many notifications waited for this break; it goes when the break ends
export const waited = () => (s(), st.waited(ticking.now))
