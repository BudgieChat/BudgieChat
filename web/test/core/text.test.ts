import { expect, test } from 'vitest'
import type { Block } from '../../src/core/types'
import { decodeMentions, encodeMentions, mentionsMe, plainText } from '../../src/core/text'

const users = [
  { id: '1', display_name: 'Ada' },
  { id: '2', display_name: 'Ada Lovelace' },
  { id: '3', display_name: 'Bob' },
]
const names: Record<string, string> = { '1': 'Ada', '2': 'Ada Lovelace', '3': 'Bob' }
const nameOf = (id: string) => names[id] ?? 'unknown'

test('encodeMentions', () => {
  expect(encodeMentions('hi @Bob, see @Ada Lovelace and @Ada', users)).toBe(
    'hi <@3>, see <@2> and <@1>',
  )
  expect(encodeMentions('@here lunch? @channel', users)).toBe('<!here> lunch? <!channel>')
  expect(encodeMentions('mail bob@Bob.com or @Bobby', users)).toBe('mail bob@Bob.com or @Bobby')
  expect(encodeMentions('run `@Bob` and\n```\n@here\n```\n@Bob', users)).toBe(
    'run `@Bob` and\n```\n@here\n```\n<@3>',
  )
})

test('decodeMentions is the other way', () => {
  const body = 'hi <@3>, see <@2> and <!here>'

  expect(decodeMentions(body, nameOf)).toBe('hi @Bob, see @Ada Lovelace and @here')
  expect(encodeMentions(decodeMentions(body, nameOf), users)).toBe(body)
})

test('plainText', () => {
  const blocks: Block[] = [
    {
      t: 'p',
      c: [
        { t: 'text', v: 'hi ' },
        { t: 'mention', v: '3' },
        { t: 'br' },
        { t: 'b', c: [{ t: 'text', v: 'look' }] },
      ],
    },
    {
      t: 'pre',
      lang: 'go',
      v: 'func main',
    },
    { t: 'ul', c: [{ t: 'li', c: [{ t: 'p', c: [{ t: 'mention', v: 'here' }] }] }] },
  ]

  expect(plainText(blocks, nameOf)).toBe('hi @Bob look func main @here')
})

test('mentionsMe', () => {
  const p = (...c: Block[]) => c
  const me: Block = { t: 'p', c: [{ t: 'b', c: [{ t: 'mention', v: '1' }] }] }
  const other: Block = { t: 'p', c: [{ t: 'mention', v: '3' }] }
  const here: Block = {
    t: 'ul',
    c: [{ t: 'li', c: [{ t: 'p', c: [{ t: 'mention', v: 'here' }] }] }],
  }
  const code: Block = { t: 'pre', v: '<@1>' }

  expect(mentionsMe(p(me), '1')).toBe(true)
  expect(mentionsMe(p(other, code), '1')).toBe(false)
  expect(mentionsMe(p(here), '1')).toBe(true)
  expect(mentionsMe([], '1')).toBe(false)
})
