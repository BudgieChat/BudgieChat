import { expect, test } from 'vitest'
import type { Block } from '../../src/core/types'
import { decodeMentions, encodeMentions, mentionsMe, plainText } from '../../src/core/text'

const users = [
  { id: '1', display_name: 'Ada', nick: 'ada' },
  { id: '2', display_name: 'Ada Lovelace', nick: 'ada.l' },
  { id: '3', display_name: 'Bob', nick: 'bob' },
]
const names: Record<string, string> = { '1': 'ada', '2': 'ada.l', '3': 'bob' }
const nameOf = (id: string) => names[id] ?? 'unknown'

test('encodeMentions', () => {
  expect(encodeMentions('hi @Bob, see @ada.l and @Ada', users)).toBe('hi <@3>, see <@2> and <@1>')
  expect(encodeMentions('@here lunch? @channel', users)).toBe('<!here> lunch? <!channel>')
  expect(encodeMentions('mail bob@Bob.com or @Bobby', users)).toBe('mail bob@Bob.com or @Bobby')
  expect(encodeMentions('run `@bob` and\n```\n@here\n```\n@bob', users)).toBe(
    'run `@bob` and\n```\n@here\n```\n<@3>',
  )
  // without a nick nobody is reached by name
  expect(encodeMentions('@Budgie', [{ id: '9', display_name: 'Budgie' }])).toBe('@Budgie')
})

test('decodeMentions is the other way', () => {
  const body = 'hi <@3>, see <@2> and <!here>'

  expect(decodeMentions(body, nameOf)).toBe('hi @bob, see @ada.l and @here')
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

  expect(plainText(blocks, nameOf)).toBe('hi @bob look func main @here')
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
