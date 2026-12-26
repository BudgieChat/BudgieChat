// Mentions: nick rules, encodeMentions, the edit round trip, the popup rows, unicode
// boundaries and the joiner decodeMentions puts in.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, test } from 'vitest'
import { decodeMentions, encodeMentions, mentionLabel, mentionRows } from '../../src/core/text'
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

const J = '⁠'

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
  test('a name never matches, only a nick', () => {
    expect(encodeMentions('@Bob hi', users)).toBe('@Bob hi')
    expect(encodeMentions('@Veli Kaya hi', users)).toBe('@Veli Kaya hi')
  })
  test('channel and here stay', () => {
    expect(encodeMentions('@here @channel @here.', users)).toBe('<!here> <!channel> <!here>.')
  })
  test('regex characters in nick and names', () => {
    const us = [u('9', 'C++ (dev)'), u('8', 'x', 'a.b')]

    expect(encodeMentions('@a.b and @aXb and @C++ (dev)', us)).toBe('<@8> and @aXb and @C++ (dev)')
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
  const users = [u('1', 'Ergin Eker', 'ergin.eker'), u('2', 'Bob', 'bob'), u('3', 'Ali', 'ali')]
  const label = (id: string) => mentionLabel(users.find((x) => x.id === id))
  const same = (body: string) => encodeMentions(decodeMentions(body, label), users)

  test('plain mentions come back the same', () => {
    expect(same('hi <@1>, <@2>. <@3>! and <!here>')).toBe('hi <@1>, <@2>. <@3>! and <!here>')
    expect(same('(<@1>)')).toBe('(<@1>)')
  })
  test('a mention right before a letter after a dot keeps its target', () => {
    expect(same('<@3>.thanks')).toBe('<@3>.thanks')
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
    u('3', 'Mehmet Ali', 'mehmet'),
    u('4', 'Mehmet Ali'), // no nick: not listed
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
  test('no case and no accents, Turkish letters too', () => {
    const list = [u('1', 'İrem Işık Çelik', 'polat')]

    for (const q of ['irem', 'İREM', 'isik', 'ışık', 'celik'])
      expect(mentionRows(list, q).map((x) => x.id)).toEqual(['1'])
  })
  test('rows carry name and nick', () => {
    expect(mentionRows(users, 'esr')[0]).toEqual({ id: '2', name: 'Esra Alpay', nick: 'esra' })
    expect(mentionRows(users, 'meh')).toEqual([{ id: '3', name: 'Mehmet Ali', nick: 'mehmet' }])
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
  test('people without a nick are not listed', () => {
    expect(mentionRows([{ id: '1', display_name: 'Ada Lovelace' }], 'lov')).toEqual([])
  })
  test('empty query lists people', () => {
    expect(mentionRows(users, '').map((x) => x.id)).toEqual(['1', '2', '3', '5', '', ''])
  })
})

describe('unicode nick boundary', () => {
  const us = [u('1', 'Ali Veli', 'ali'), u('2', 'Sukru', 'sukru')]
  const enc = (s: string) => encodeMentions(s, us)

  test('a turkish or other unicode letter right after the nick means nobody', () => {
    for (const t of [
      '@alişan',
      '@alıx',
      '@aliİ',
      '@aliö',
      '@ali.şükrü',
      '@ali.ş',
      '@aliß',
      '@aliж',
      '@ali中',
    ])
      expect(enc(t), t).toBe(t)
  })
  test('unicode digit after the nick means nobody', () => {
    expect(enc('@ali٣')).toBe('@ali٣') // arabic-indic digit
    expect(enc('@ali.٣')).toBe('@ali.٣')
    expect(enc('@ali1')).toBe('@ali1')
    expect(enc('@ali_')).toBe('@ali_')
  })
  test('things that do not glue still mention', () => {
    expect(enc('@ali şükrü')).toBe('<@1> şükrü')
    expect(enc('@ali.')).toBe('<@1>.')
    expect(enc('@ali..x')).toBe('<@1>..x')
    expect(enc('@ali.\nx')).toBe('<@1>.\nx')
    expect(enc('@ali-şükrü')).toBe('<@1>-şükrü')
    expect(enc('@ali,şükrü')).toBe('<@1>,şükrü')
    expect(enc('@ali😀')).toBe('<@1>😀')
    expect(enc('@ali)')).toBe('<@1>)')
    expect(enc('@ali?')).toBe('<@1>?')
  })
  test('uppercase nick text still matches and the boundary still applies', () => {
    expect(enc('@ALI x')).toBe('<@1> x')
    expect(enc('@ALIŞ')).toBe('@ALIŞ')
  })
  test('kelvin sign and dotless i never trigger', () => {
    const v = [u('1', 'K', 'kerem')]

    expect(encodeMentions('@\u212Aerem', v)).toBe('@\u212Aerem')
    expect(encodeMentions('@kereM', v)).toBe('<@1>')
    expect(encodeMentions('@ıali', [u('1', 'A', 'iali')])).toBe('@ıali')
  })
  test('astral letter after the nick (surrogate pair) means nobody', () => {
    expect(enc('@ali\u{1D4D0}')).toBe('@ali\u{1D4D0}') // math bold script A, a letter
  })
  test('very long text and many mentions stay linear enough', () => {
    const t = ('@ali ' + 'x'.repeat(50) + ' ').repeat(2000)
    const t0 = Date.now()

    expect(enc(t).split('<@1>').length - 1).toBe(2000)
    expect(Date.now() - t0).toBeLessThan(3000)
  })
  test('a nick followed by a unicode letter is nobody, even when it is a name', () => {
    const v = [u('1', 'X', 'ali'), u('2', 'Aliş')]

    expect(encodeMentions('@Aliş', v)).toBe('@Aliş')
    expect(encodeMentions('@ali', v)).toBe('<@1>')
    expect(encodeMentions('@alişx', v)).toBe('@alişx')
  })
})

describe('adjacent mentions and what comes before', () => {
  const us = [u('3', 'Ali', 'ali'), u('1', 'Ergin Eker', 'ergin.eker'), u('2', 'Bob', 'bob')]
  const label = (id: string) => mentionLabel(us.find((x) => x.id === id))
  const dec = (b: string) => decodeMentions(b, label)
  const rt = (b: string) => encodeMentions(dec(b), us)

  test('joiner goes before a mention only when no whitespace or ( precedes', () => {
    expect(dec('<@3><@1>')).toBe(`@ali${J}@ergin.eker`)
    expect(dec('<@3> <@1>')).toBe('@ali @ergin.eker')
    expect(dec('(<@3>)')).toBe('(@ali)')
    expect(dec('<@3>\n<@1>')).toBe('@ali\n@ergin.eker')
    expect(dec('<@3>\t<@1>')).toBe('@ali\t@ergin.eker')
    expect(dec('x<@3>')).toBe(`x${J}@ali`)
    expect(dec('<@3>.<@1>')).toBe(`@ali.${J}@ergin.eker`)
    expect(dec('<@3>,<@1>')).toBe(`@ali,${J}@ergin.eker`)
    expect(dec('<!here><!channel>')).toBe(`@here${J}@channel`)
    expect(dec('<@3><!here>')).toBe(`@ali${J}@here`)
  })
  test('first mention at index 0 gets no joiner', () => {
    expect(dec('<@3>')).toBe('@ali')
    expect(dec('<!here> x')).toBe('@here x')
  })
  test('round trip with every glue shape', () => {
    for (const b of [
      '<@3><@1>',
      '<@3><@2><@1>',
      '<@3><@3><@3>',
      '<@3>.<@1>',
      '<@3>,<@1>',
      '<@3>-<@1>',
      '<@3>:<@1>',
      '<@3>/<@1>',
      '<@3>"<@1>"',
      'x<@4>'.replace('4', '2'),
      'x<@3>',
      'şş<@3>',
      '1<@3>',
      '_<@3>',
      '😀<@3>',
      '😀<@3>😀',
      '<@3>😀<@1>',
      '<!here><@3>',
      '<@3><!here>',
      '<!here><!channel>',
      '<!here>.<!channel>',
      'a<!here>b<!channel>c',
      '<@3>\n<@1>',
      '(<@3>)(<@1>)',
      '<@3>.ş<@1>',
      '<@3>.<@1>.<@2>.x',
      '.<@3>',
      '-<@3>',
      "'<@3>'",
      '<@1>.eker',
      '<@1>.ekerx',
      '<@3>.<@3>',
    ])
      expect(rt(b), b).toBe(b)
  })
  test('adjacent mentions do not leave the joiner behind in the sent text', () => {
    expect(encodeMentions(dec('<@3><@1>'), us)).not.toContain(J)
  })
  test('seeded fuzz: decode then encode is the identity for bodies made of mentions and glue', () => {
    let seed = 20261110
    const rnd = (n: number) => {
      seed = (seed * 1664525 + 1013904223) >>> 0

      return seed % n
    }
    const toks = [
      '<@3>',
      '<@1>',
      '<@2>',
      '<!here>',
      '<!channel>',
      ' ',
      '  ',
      '\n',
      '.',
      '..',
      ',',
      '-',
      '_',
      '(',
      ')',
      '"',
      'a',
      'x1',
      'ş',
      'İ',
      'ı',
      '7',
      '٣',
      '😀',
      'eker',
      'ali',
      'Bob',
      'Ali Veli',
      '!',
    ]

    for (let i = 0; i < 4000; i++) {
      let b = ''

      for (let k = 1 + rnd(8); k > 0; k--) b += toks[rnd(toks.length)]

      expect(rt(b), JSON.stringify(b)).toBe(b)
    }
  })
  test('no mention in the body means decode is the identity', () => {
    expect(dec('a @ali b')).toBe('a @ali b')
    expect(dec('<@x>')).toBe('<@x>')
    expect(dec('<@>')).toBe('<@>')
  })
})

describe('joiner after mention', () => {
  const us = [u('3', 'Ali', 'ali'), u('1', 'Ergin Eker', 'ergin.eker'), u('2', 'Bob', 'bob')]
  const label = (id: string) => mentionLabel(us.find((x) => x.id === id))
  const dec = (b: string) => decodeMentions(b, label)
  const rt = (b: string) => encodeMentions(dec(b), us)

  test('letter, digit, underscore or .letter after a mention gets the joiner', () => {
    expect(dec('<@3>.thanks')).toBe(`@ali${J}.thanks`)
    expect(dec('<@3>thanks')).toBe(`@ali${J}thanks`)
    expect(dec('<@3>1')).toBe(`@ali${J}1`)
    expect(dec('<@3>_x')).toBe(`@ali${J}_x`)
    expect(dec('<@3>.5')).toBe(`@ali${J}.5`)
    expect(dec('<@3>.ş')).toBe(`@ali${J}.ş`)
    expect(dec('<@2>İstanbul')).toBe(`@bob${J}İstanbul`)
    expect(dec('<!here>.x')).toBe(`@here${J}.x`)
  })
  test('no joiner where nothing glues', () => {
    expect(dec('<@3>')).toBe('@ali')
    expect(dec('<@3>.')).toBe('@ali.')
    expect(dec('<@3>. x')).toBe('@ali. x')
    expect(dec('<@3>, x')).toBe('@ali, x')
    expect(dec('<@3> x')).toBe('@ali x')
    expect(dec('<@3>..x')).toBe('@ali..x')
    expect(dec('<@3>.\n')).toBe('@ali.\n')
    expect(dec('<@3>-x')).toBe('@ali-x')
    expect(dec('<!here>')).toBe('@here')
  })
  test('round trip keeps the target', () => {
    for (const b of [
      '<@3>.thanks',
      '<@3>thanks',
      '<@3>.5',
      '<@3>_x',
      '<@1>.x',
      '<@1>x',
      '<@2>.x',
      '<@2>x',
      '<@3>.',
      '<@3>.. x',
      'a <@3>.b <@1>.c <@2>.d <!here>.e <!channel>f',
    ])
      expect(rt(b), b).toBe(b)
  })
  test('without the joiner the old confusion would show', () => {
    // sanity: the raw text without the joiner is not a mention of ali
    expect(encodeMentions('@ali.thanks', us)).toBe('@ali.thanks')
  })
  test('user typed joiner is dropped, and nothing else is', () => {
    expect(encodeMentions(`hi${J}there @ali`, us)).toBe('hithere <@3>')
    expect(encodeMentions('zero​width  nbsp', us)).toBe('zero​width  nbsp')
  })
  test('mention then joiner then punctuation is a plain mention', () => {
    expect(encodeMentions(`@ali${J}.x`, us)).toBe('<@3>.x')
    expect(encodeMentions(`@Bob${J}x`, us)).toBe('<@2>x')
  })
  test('adjacent mentions survive an edit', () => {
    expect(rt('<@3><@1>')).toBe('<@3><@1>')
    expect(rt('<@3>(<@1>)')).toBe('<@3>(<@1>)')
    expect(rt('<@3>.<@1>')).toBe('<@3>.<@1>')
  })
  test('empty and mention-free bodies are untouched', () => {
    expect(dec('')).toBe('')
    expect(dec('plain text.x')).toBe('plain text.x')
  })
})
