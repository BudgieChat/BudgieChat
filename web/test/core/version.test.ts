import { expect, it } from 'vitest'
import { outdated } from '../../src/core/version'

const min = { version: '1.0.0', build: 19 }

it('goes by the version first, then the build', () => {
  expect(outdated({ version: '1.0.0', build: 18 }, min)).toBe(true)
  expect(outdated({ version: '1.0.0', build: 19 }, min)).toBe(false)
  expect(outdated({ version: '1.0.1', build: 3 }, min)).toBe(false)
  expect(outdated({ version: '0.9.9', build: 99 }, min)).toBe(true)
  expect(outdated({ version: '1.10.0' }, { version: '1.9.0' })).toBe(false)
  expect(outdated({ version: '1.0' }, { version: '1.0.1' })).toBe(true)
})

it('skips the build when either side has none', () => {
  expect(outdated({ version: '1.0.0', build: 1 }, { version: '1.0.0', build: null })).toBe(false)
  expect(outdated({ version: '1.0.0', build: null }, min)).toBe(false)
})

it('lets the app in when a version is unreadable', () => {
  expect(outdated({ version: '' }, min)).toBe(false)
  expect(outdated({ version: '1.0.0' }, { version: '1.0.0 (19)' })).toBe(false)
  expect(outdated({ version: '0.0.1' }, { version: '0.0.0' })).toBe(false)
})
