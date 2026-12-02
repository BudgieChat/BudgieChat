import { expect, test } from 'vitest'
import { fromLocalInput, nextMondayAt9, presets, tomorrowAt9 } from '../../src/core/remind'

// local times: the tests run in any zone
const at = (y: number, mo: number, d: number, h = 14, mi = 30) => new Date(y, mo - 1, d, h, mi)

test('tomorrow 9:00', () => {
  expect(tomorrowAt9(at(2026, 10, 31))).toEqual(at(2026, 11, 1, 9, 0))
})

test('next monday 9:00', () => {
  expect(nextMondayAt9(at(2026, 10, 30))).toEqual(at(2026, 11, 2, 9, 0)) // friday
  expect(nextMondayAt9(at(2026, 11, 1))).toEqual(at(2026, 11, 2, 9, 0)) // sunday
  expect(nextMondayAt9(at(2026, 11, 2, 8, 0))).toEqual(at(2026, 11, 9, 9, 0)) // monday, before 9
})

test('presets', () => {
  const now = at(2026, 10, 30)
  const list = presets(now)

  expect(list.map((p) => p.label)).toHaveLength(5)
  expect(list[0].at.getTime() - now.getTime()).toBe(20 * 60_000)
  expect(list[2].at.getTime() - now.getTime()).toBe(3 * 3600_000)
})

test('datetime-local', () => {
  expect(fromLocalInput('2026-11-02T09:15')).toEqual(at(2026, 11, 2, 9, 15))
  expect(fromLocalInput('')).toBeNull()
  expect(fromLocalInput('nope')).toBeNull()
})

// the same, where the clocks change; each zone is set only for its test
function inZone(tz: string, run: () => void) {
  const was = process.env.TZ

  process.env.TZ = tz

  try {
    // a zone the runtime does not take would test nothing
    expect(new Date(2026, 0, 1).getTimezoneOffset()).not.toBe(
      new Date(2026, 6, 1).getTimezoneOffset(),
    )
    run()
  } finally {
    if (was === undefined) delete process.env.TZ
    else process.env.TZ = was
  }
}

// at 9:00 local on the day after, whatever the length of the day between
const isNineOn = (d: Date, y: number, mo: number, day: number) =>
  expect([d.getFullYear(), d.getMonth() + 1, d.getDate(), d.getHours(), d.getMinutes()]).toEqual([
    y,
    mo,
    day,
    9,
    0,
  ])

test.each([
  ['Europe/Berlin', [2026, 3, 28], [2026, 3, 29], [2026, 10, 24], [2026, 10, 25]],
  ['America/New_York', [2026, 3, 7], [2026, 3, 8], [2026, 10, 31], [2026, 11, 1]],
])('tomorrow 9:00 across a clock change in %s', (tz, ...days) =>
  inZone(tz, () => {
    for (let i = 0; i < days.length; i += 2) {
      const [y, mo, d] = days[i]
      const next = days[i + 1]

      // late in the evening, and just after midnight
      for (const [h, mi] of [
        [23, 30],
        [0, 15],
        [14, 30],
      ]) {
        isNineOn(tomorrowAt9(new Date(y, mo - 1, d, h, mi)), next[0], next[1], next[2])
      }
    }
  }),
)

test.each([
  ['Europe/Berlin', [2026, 3, 27], [2026, 3, 30], [2026, 10, 23], [2026, 10, 26]],
  ['America/New_York', [2026, 3, 6], [2026, 3, 9], [2026, 10, 30], [2026, 11, 2]],
])('next monday 9:00 across a clock change in %s', (tz, ...days) =>
  inZone(tz, () => {
    for (let i = 0; i < days.length; i += 2) {
      const [y, mo, d] = days[i]
      const monday = days[i + 1]

      for (const [h, mi] of [
        [23, 30],
        [0, 15],
        [14, 30],
      ]) {
        isNineOn(nextMondayAt9(new Date(y, mo - 1, d, h, mi)), monday[0], monday[1], monday[2])
      }
    }
  }),
)
