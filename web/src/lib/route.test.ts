import { expect, test } from 'vitest'
import { channelPath, matchRoute } from './route'

test('matchRoute', () => {
  expect(matchRoute('/')).toEqual({ name: 'home' })
  expect(matchRoute('/c/12')).toEqual({ name: 'channel', id: '12' })
  expect(matchRoute('/c/12/t/340')).toEqual({ name: 'channel', id: '12', rootId: '340' })
  expect(matchRoute('/c/12/settings')).toEqual({ name: 'settings', id: '12' })
  expect(matchRoute('/invite/a1%2Fb')).toEqual({ name: 'invite', token: 'a1/b' })
  expect(matchRoute('/reset/x-y')).toEqual({ name: 'reset', token: 'x-y' })
  expect(matchRoute('/dm/new')).toEqual({ name: 'newdm' })
  expect(matchRoute('/c/abc')).toEqual({ name: 'notfound' })
  expect(matchRoute('/nope')).toEqual({ name: 'notfound' })
})

test('channelPath', () => {
  expect(channelPath('4')).toBe('/c/4')
  expect(channelPath('4', null)).toBe('/c/4')
  expect(channelPath('4', '120')).toBe('/c/4/t/120')
})

test('a cut link is not found, not a crash', () => {
  expect(matchRoute('/invite/abc%E0%A4%A')).toEqual({ name: 'notfound' })
  expect(matchRoute('/reset/%')).toEqual({ name: 'notfound' })
})
