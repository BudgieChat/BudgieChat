import { expect, test } from 'vitest'
import type { CallLine } from '../../src/core/types'
import { callLineText, lineIsNews } from '../../src/core/call-line'

const names: Record<string, string> = { '1': 'Ergin Eker', '2': 'Deniz Aksoy' }
const text = (c: CallLine, other?: string) =>
  callLineText(c, '1', (id) => names[id], other, '16:21')

test('who started a call', () => {
  expect(text({ event: 'started', by: '2' })).toBe('Deniz Aksoy started a call · 16:21')
  expect(text({ event: 'started', by: '1' })).toBe('You started a call · 16:21')
})

test('a missed call has its own words for each side', () => {
  const by = (id: string): CallLine => ({
    event: 'ended',
    by: id,
    seconds: 8,
    people: 1,
    missed: true,
  })

  expect(text(by('2'), '2')).toBe('Missed call from Deniz Aksoy · 16:21')
  expect(text(by('1'), '2')).toBe('Deniz Aksoy did not answer · 16:21')
})

test('how long, and how many people where that is not clear', () => {
  const ended = (seconds: number, people: number): CallLine => ({
    event: 'ended',
    by: '1',
    seconds,
    people,
  })

  expect(text(ended(720, 2), '2')).toBe('Call ended · 12 minutes')
  expect(text(ended(1440, 5))).toBe('Call ended · 24 minutes, 5 people')
  expect(text(ended(30, 1))).toBe('Call ended · less than a minute, 1 person')
  expect(text(ended(60, 2))).toBe('Call ended · 1 minute, 2 people')
  expect(text(ended(3600, 2))).toBe('Call ended · 1 hour, 2 people')
  expect(text(ended(5100, 2))).toBe('Call ended · 1 hour 25 minutes, 2 people')
})

test('only a call I missed is news', () => {
  const missed: CallLine = { event: 'ended', by: '2', seconds: 8, people: 1, missed: true }

  expect(lineIsNews(missed, '1')).toBe(true)
  expect(lineIsNews(missed, '2')).toBe(false)
  expect(lineIsNews({ event: 'started', by: '2' }, '1')).toBe(false)
  expect(lineIsNews({ event: 'ended', by: '2', seconds: 60, people: 3 }, '1')).toBe(false)
})
