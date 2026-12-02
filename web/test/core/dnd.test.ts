import { expect, it } from 'vitest'
import { dndNow } from '../../src/core/dnd'

const since = '2026-11-03T10:00:00.000Z'
const at = (min: number) => new Date(since).getTime() + min * 60_000
const focus = { since, until: null, focus: true }

it('is off without one, and after its end', () => {
  expect(dndNow(null, true, at(0))).toBeNull()
  const until = new Date(at(10)).toISOString()

  expect(dndNow({ since, until, focus: false }, true, at(9))?.quiet).toBe(true)
  expect(dndNow({ since, until, focus: false }, true, at(10))).toBeNull()
})

it('plain stays quiet and has no phases', () => {
  const d = dndNow({ since, until: null, focus: false }, true, at(27))!

  expect(d).toMatchObject({ focus: false, lost: false, quiet: true, phaseEnd: null })
})

it('runs 25 quiet minutes and a 5 minute break, round after round', () => {
  expect(dndNow(focus, true, at(0))).toMatchObject({ focus: true, quiet: true, progress: 0 })
  expect(dndNow(focus, true, at(5))!.phaseEnd!.getTime()).toBe(at(25))
  expect(dndNow(focus, true, at(24.5))!.quiet).toBe(true)
  const br = dndNow(focus, true, at(25))!

  expect(br.quiet).toBe(false)
  expect(br.phaseEnd!.getTime()).toBe(at(30))
  expect(dndNow(focus, true, at(27.5))!.progress).toBeCloseTo(0.5)
  expect(dndNow(focus, true, at(30))).toMatchObject({ quiet: true, progress: 0 })
  expect(dndNow(focus, true, at(61))!.phaseEnd!.getTime()).toBe(at(85))
})

it('turns plain when the license ends', () => {
  expect(dndNow(focus, false, at(27))).toMatchObject({ focus: false, lost: true, quiet: true })
})

it('counts from since when the clock is behind it', () => {
  expect(dndNow(focus, true, at(-1))).toMatchObject({ quiet: true, progress: 0 })
})
