// Popup pick must encode: channel/here rows give <!channel>/<!here>, people give <@id>.
import { expect, test } from 'vitest'
import { encodeMentions, mentionRows, rowMention } from '../../src/core/text'

const us = [
  { id: '1', display_name: 'Ali Can', nick: null },
  { id: '2', display_name: 'Cem', nick: 'chef' },
]
const send = (q: string, i = 0) => encodeMentions(`@${rowMention(mentionRows(us, q)[i])} hi`, us)

test('popup pick encodes', () => {
  expect(send('channel')).toBe('<!channel> hi')
  expect(send('here')).toBe('<!here> hi')
  expect(send('ali')).toBe('<@1> hi')
  expect(send('che')).toBe('<@2> hi')
})

// people whose names collide with channel/here, and ties with nicks
const odd = [
  { id: '7', display_name: 'Channel', nick: null },
  { id: '8', display_name: 'Here', nick: null },
  { id: '9', display_name: 'Ali', nick: null },
  { id: '10', display_name: 'Veli', nick: 'ali' },
]
const sendOdd = (row: ReturnType<typeof mentionRows>[number]) =>
  encodeMentions(`@${rowMention(row)} hi`, odd)

test('person named Channel/Here stays a person, the special row stays special', () => {
  const rows = mentionRows(odd, 'channel')
  const person = rows.find((r) => r.id === '7')!
  const special = rows.find((r) => r.id === '')!

  expect(sendOdd(person)).toBe('<@7> hi')
  expect(sendOdd(special)).toBe('<!channel> hi')

  const here = mentionRows(odd, 'here')

  expect(sendOdd(here.find((r) => r.id === '8')!)).toBe('<@8> hi')
  expect(sendOdd(here.find((r) => r.id === '')!)).toBe('<!here> hi')
})

test('nickless Ali picked from popup is Ali even when another user has nick ali', () => {
  const rows = mentionRows(odd, 'ali')

  expect(sendOdd(rows.find((r) => r.id === '9')!)).toBe('<@9> hi')
  expect(sendOdd(rows.find((r) => r.id === '10')!)).toBe('<@10> hi')
})

test('empty query lists people then channel and here, every row encodes to its own target', () => {
  const rows = mentionRows(odd, '')

  expect(rows.map((r) => r.id)).toEqual(['7', '8', '9', '10', '', ''])
  expect(rows.map(sendOdd)).toEqual([
    '<@7> hi',
    '<@8> hi',
    '<@9> hi',
    '<@10> hi',
    '<!channel> hi',
    '<!here> hi',
  ])
})

test('picked mention inside a sentence with punctuation after it', () => {
  const row = mentionRows(us, 'channel')[0]

  expect(encodeMentions(`hey @${rowMention(row)}, look`, us)).toBe('hey <!channel>, look')
})
