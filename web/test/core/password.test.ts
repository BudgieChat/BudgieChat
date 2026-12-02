import { expect, it } from 'vitest'
import { passwordOk, RULES } from '../../src/core/password'

const missing = (p: string) => RULES.filter((r) => !r.ok(p)).map((r) => r.label)

it('needs 8 characters, both cases, a digit and a symbol', () => {
  expect(passwordOk('Est@2233')).toBe(true)
  expect(missing('Es@2233')).toEqual(['8 characters or more'])
  expect(missing('EST@2233')).toEqual(['A lowercase letter'])
  expect(missing('est@2233')).toEqual(['An uppercase letter'])
  expect(missing('Est@abcd')).toEqual(['A digit'])
  expect(missing('Est22334')).toEqual(['A symbol, like ! or #'])
})

it('takes letters of any language and counts characters, not bytes', () => {
  expect(passwordOk('Şğü@2233')).toBe(true)
  expect(passwordOk('İı@22')).toBe(false)
})
