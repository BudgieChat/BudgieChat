// Tests of the mention system (nick, popup rows, edit round trip).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, test } from 'vitest'
import {
  decodeMentions,
  encodeMentions,
  mentionLabel,
  mentionRows,
  typedMention,
} from '../../src/core/text'
import { isValidNick, nickProblem, normNick, RESERVED, suggestNick } from '../../src/core/nick'

const fixture = JSON.parse(
  readFileSync(
    fileURLToPath(new URL('../../../internal/user/testdata/nicks.json', import.meta.url)),
    'utf8',
  ),
) as {
  reserved: string[]
  valid: string[]
  invalid: string[]
  normalize: [string, string][]
  suggest: [string, string][]
}

const u = (id: string, display_name: string, nick: string | null = null) => ({
  id,
  display_name,
  nick,
})

describe('nick rules (same fixture as the Go side)', () => {
  test('reserved', () => {
    for (const n of fixture.reserved) expect(nickProblem(n), n).toMatch(/reserved/)

    expect([...RESERVED].sort()).toEqual([...fixture.reserved].sort())
  })
  test('valid and invalid', () => {
    for (const n of fixture.valid) expect(nickProblem(normNick(n)), n).toBe('')

    for (const n of fixture.invalid)
      expect(nickProblem(normNick(n)), JSON.stringify(n)).not.toBe('')

    expect(isValidNick('ergin.eker')).toBe(true)
    expect(isValidNick('Ergin')).toBe(false) // callers normalize first
  })
  test('normalize', () => {
    for (const [a, b] of fixture.normalize) expect(normNick(a)).toBe(b)

    expect(normNick('İ')).toBe('İ') // ASCII only
  })
  test('suggestNick', () => {
    for (const [a, b] of fixture.suggest) expect(suggestNick(a), a).toBe(b)

    expect(suggestNick('')).toBe('')
    expect(suggestNick('a.')).toBe('a')
    expect(suggestNick('A'.repeat(40))).toBe('a'.repeat(15))
    expect(suggestNick('abcdefghijklmn.o')).toBe('abcdefghijklmn') // cut at a dot
    expect(suggestNick('İİ')).toBe('ii')
    expect(suggestNick('Iı')).toBe('ii')

    // whatever it makes is either empty or valid when long enough
    for (const [a] of fixture.suggest) {
      const s = suggestNick(a)

      if (s.length >= 2) expect(nickProblem(s), a).toBe('')
    }
  })
})

describe('encodeMentions with nicks', () => {
  const users = [
    u('1', 'Ergin Eker', 'ergin.eker'),
    u('2', 'Ergin', 'ergin'),
    u('3', 'Ergin'), // no nick, same name as nick 2
    u('4', 'Bob'),
    u('5', 'Ali Veli', 'ali'),
    u('6', 'Veli Kaya', 'vk'),
  ]

  test('punctuation, case, parens', () => {
    expect(encodeMentions('@ergin.eker', users)).toBe('<@1>')
    expect(encodeMentions('@Ergin.Eker', users)).toBe('<@1>')
    expect(encodeMentions('@ERGIN.EKER.', users)).toBe('<@1>.')
    expect(encodeMentions('@ergin.eker, hi', users)).toBe('<@1>, hi')
    expect(encodeMentions('(@ergin.eker)', users)).toBe('(<@1>)')
    expect(encodeMentions('hi\n@ali\n@ali!', users)).toBe('hi\n<@5>\n<@5>!')
    expect(encodeMentions('@ali?', users)).toBe('<@5>?')
    expect(encodeMentions("@ali's", users)).toBe("<@5>'s")
  })
  test('code stays', () => {
    expect(encodeMentions('`@ali` and @ali', users)).toBe('`@ali` and <@5>')
    expect(encodeMentions('```\n@ali\n```\n@ali', users)).toBe('```\n@ali\n```\n<@5>')
    expect(encodeMentions('```\n@ali', users)).toBe('```\n@ali') // open fence
  })
  test('nick before name', () => {
    expect(encodeMentions('@ergin hi', users)).toBe('<@2> hi')
  })
  test('prefix clash', () => {
    expect(encodeMentions('@ergin.eker x @ergin y', users)).toBe('<@1> x <@2> y')
    expect(encodeMentions('@ergin.ekerx', users)).toBe('@ergin.ekerx')
    expect(encodeMentions('@ergin.x', users)).toBe('@ergin.x')
    expect(encodeMentions('@ergin_x', users)).toBe('@ergin_x')
    expect(encodeMentions('@ergin2', users)).toBe('@ergin2')
  })
  test('email like text', () => {
    expect(encodeMentions('ali@ergin.eker', users)).toBe('ali@ergin.eker')
    expect(encodeMentions('mail@ali', users)).toBe('mail@ali')
  })
  test('nickless user matches by name, nick user does not match by name', () => {
    expect(encodeMentions('@Bob hi', users)).toBe('<@4> hi')
    expect(encodeMentions('@Veli Kaya hi', users)).toBe('@Veli Kaya hi')
  })
  test('channel and here stay', () => {
    expect(encodeMentions('@here @channel @here.', users)).toBe('<!here> <!channel> <!here>.')
  })
  test('regex characters in nick and names', () => {
    const us = [u('9', 'C++ (dev)'), u('8', 'x', 'a.b')]

    expect(encodeMentions('@a.b and @aXb and @C++ (dev)', us)).toBe('<@8> and @aXb and <@9>')
  })
  test('nick equal to a user id or digits', () => {
    const us = [u('7', 'Num', '42'), u('42', 'Other')]

    expect(encodeMentions('@42', us)).toBe('<@7>')
  })
  test('a nick that is a prefix of an already made token does not re-match', () => {
    const us = [u('1', 'A', 'a1'), u('2', 'B', '1')]

    expect(encodeMentions('@a1 @1', us)).toBe('<@1> <@2>')
  })
  test('empty users, empty text', () => {
    expect(encodeMentions('', users)).toBe('')
    expect(encodeMentions('@x', [])).toBe('@x')
  })
})

describe('edit round trip', () => {
  const users = [u('1', 'Ergin Eker', 'ergin.eker'), u('2', 'Bob'), u('3', 'Ali', 'ali')]
  const label = (id: string) => mentionLabel(users.find((x) => x.id === id))
  const same = (body: string) => encodeMentions(decodeMentions(body, label), users)

  test('plain mentions come back the same', () => {
    expect(same('hi <@1>, <@2>. <@3>! and <!here>')).toBe('hi <@1>, <@2>. <@3>! and <!here>')
    expect(same('(<@1>)')).toBe('(<@1>)')
  })
  test('a mention right before a letter after a dot keeps its target', () => {
    expect(same('<@3>.thanks')).toBe('<@3>.thanks')
  })
  test('a nickless person whose name is another person nick keeps their target', () => {
    const us = [u('1', 'Ali', 'ali'), u('2', 'Ali')]
    const lab = (id: string) => {
      const x = us.find((y) => y.id === id)

      return typedMention(x?.nick, mentionLabel(x))
    }

    expect(encodeMentions(decodeMentions('<@2>', lab), us)).toBe('<@2>')
    expect(encodeMentions(decodeMentions('<@1>', lab), us)).toBe('<@1>')
  })
})

describe('mentionLabel', () => {
  test('nick, then name, then Unknown', () => {
    expect(mentionLabel(u('1', 'Ada L', 'ada'))).toBe('ada')
    expect(mentionLabel(u('1', 'Ada L'))).toBe('Ada L')
    expect(mentionLabel(undefined)).toBe('Unknown')
    expect(mentionLabel({ id: '1', display_name: 'Ada L' })).toBe('Ada L') // old server: no nick key
  })
})

describe('mentionRows', () => {
  const users = [
    u('1', 'Ergin Eker', 'ergin.eker'),
    u('2', 'Esra Alpay', 'esra'),
    u('3', 'Mehmet Ali'),
    u('4', 'Mehmet Ali'), // same name, no nick: one row
    u('5', 'Zeki', 'er.zeki'),
  ]

  test('nick prefix, any word of the name, case', () => {
    const r = mentionRows(users, 'er').map((x) => x.id)

    expect(r).toEqual(['1', '5']) // ergin (nick+name), er.zeki (nick)
    expect(mentionRows(users, 'ALI').map((x) => x.id)).toEqual(['3']) // second word of a name
    expect(mentionRows(users, 'eker').map((x) => x.id)).toEqual(['1'])
    expect(mentionRows(users, 'ergin e').map((x) => x.id)).toEqual(['1']) // name with a space
    expect(mentionRows(users, 'zzz')).toEqual([])
  })
  test('rows carry name and nick', () => {
    expect(mentionRows(users, 'esr')[0]).toEqual({ id: '2', name: 'Esra Alpay', nick: 'esra' })
    expect(mentionRows(users, 'meh')).toEqual([{ id: '3', name: 'Mehmet Ali', nick: null }])
  })
  test('channel and here at the end', () => {
    expect(mentionRows(users, 'he').map((x) => x.name)).toEqual(['here'])
    const all = mentionRows([], '')

    expect(all.map((x) => x.name)).toEqual(['channel', 'here'])
    expect(all.every((x) => x.id === '' && x.nick === null)).toBe(true)
  })
  test('at most 8', () => {
    const many = Array.from({ length: 20 }, (_, i) => u(String(i), `Name ${i}`, `n${i}`))

    expect(mentionRows(many, '').length).toBe(8)
    expect(mentionRows(many, 'n').length).toBe(8)
    expect(mentionRows(many.slice(0, 8), 'n').length).toBe(8)
    expect(mentionRows(many.slice(0, 3), '').map((x) => x.name)).toEqual([
      'Name 0',
      'Name 1',
      'Name 2',
      'channel',
      'here',
    ])
  })
  test('an old server without nick keys still works', () => {
    const old = [{ id: '1', display_name: 'Ada Lovelace' }]

    expect(mentionRows(old, 'lov')).toEqual([{ id: '1', name: 'Ada Lovelace', nick: null }])
  })
  test('empty query lists people', () => {
    expect(mentionRows(users, '').map((x) => x.id)).toEqual(['1', '2', '3', '5', '', ''])
  })
})
