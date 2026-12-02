import { expect, it, vi } from 'vitest'
import { isOneEmoji, loadEmoji, moveSpot, recentEmoji, rememberEmoji, searchEmoji } from './emoji'

it('loads the groups, all of them fit what the server takes', async () => {
  const groups = await loadEmoji()
  expect(groups.map((g) => g.name)).toEqual([
    'People',
    'Nature',
    'Food',
    'Travel',
    'Activities',
    'Objects',
    'Symbols',
    'Flags',
  ])
  for (const g of groups) {
    expect(g.list.length).toBeGreaterThan(50)
    for (const e of g.list) {
      expect(/\s/.test(e.unicode)).toBe(false)
      expect(new TextEncoder().encode(e.unicode).length).toBeLessThanOrEqual(64)
    }
  }
})

it('searches names first, then tags, at the start of words', async () => {
  const groups = await loadEmoji()
  const par = searchEmoji(groups, 'par').map((e) => e.unicode)
  expect(par).toContain('🎉')
  expect(par).toContain('🦜')
  const named = searchEmoji(groups, 'parrot')
  expect(named[0].unicode).toBe('🦜')
  expect(searchEmoji(groups, 'arrot')).toEqual([])
  expect(searchEmoji(groups, 'parrrot')).toEqual([])
  expect(searchEmoji(groups, '  ')).toEqual([])
  expect(searchEmoji(groups, 'red heart').map((e) => e.unicode)).toContain('❤️')
})

it('knows one emoji from anything else', () => {
  for (const e of ['🦜', '❤️', '👍🏽', '🇹🇷', '👨‍👩‍👧', '1️⃣', ' 🎉 ']) expect(isOneEmoji(e)).toBe(true)
  for (const s of ['', 'par', '1', '🎉🎉', '🎉 a', '*']) expect(isOneEmoji(s)).toBe(false)
})

it('moves over groups with arrow keys', () => {
  const sizes = [8, 18, 0, 3] // rows of 8
  expect(moveSpot(sizes, null, 'ArrowDown', 8)).toEqual([0, 0])
  expect(moveSpot(sizes, [0, 0], 'ArrowRight', 8)).toEqual([0, 1])
  expect(moveSpot(sizes, [0, 7], 'ArrowRight', 8)).toEqual([1, 0])
  expect(moveSpot(sizes, [1, 0], 'ArrowLeft', 8)).toEqual([0, 7])
  expect(moveSpot(sizes, [0, 0], 'ArrowLeft', 8)).toEqual([0, 0])
  expect(moveSpot(sizes, [0, 3], 'ArrowDown', 8)).toEqual([1, 3])
  expect(moveSpot(sizes, [1, 3], 'ArrowUp', 8)).toEqual([0, 3])
  // the row of 2 under 16: the last one, then over the empty group
  expect(moveSpot(sizes, [1, 15], 'ArrowDown', 8)).toEqual([1, 17])
  expect(moveSpot(sizes, [1, 17], 'ArrowDown', 8)).toEqual([3, 1])
  expect(moveSpot(sizes, [3, 2], 'ArrowUp', 8)).toEqual([1, 17])
  expect(moveSpot(sizes, [3, 2], 'ArrowDown', 8)).toEqual([3, 2])
  expect(moveSpot([], null, 'ArrowDown', 8)).toBeNull()
})

it('keeps what you used last first', () => {
  const saved = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (k: string) => saved.get(k) ?? null,
    setItem: (k: string, v: string) => saved.set(k, v),
  })
  expect(recentEmoji()).toHaveLength(8)
  rememberEmoji('🦜')
  rememberEmoji('👍')
  expect(recentEmoji().slice(0, 2)).toEqual(['👍', '🦜'])
  expect(new Set(recentEmoji()).size).toBe(8)
  vi.unstubAllGlobals()
})
