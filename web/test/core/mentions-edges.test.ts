// Mentions: unicode nick boundary, adjacent mentions, seeded round-trip fuzz.
import { describe, expect, test } from 'vitest'
import { decodeMentions, encodeMentions, mentionLabel } from '../../src/core/text'

const u = (id: string, display_name: string, nick: string | null = null) => ({
  id,
  display_name,
  nick,
})

const J = '⁠'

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
  test('nick next to a name that continues with a unicode letter', () => {
    const v = [u('1', 'X', 'ali'), u('2', 'Aliş')]

    expect(encodeMentions('@Aliş', v)).toBe('<@2>')
    expect(encodeMentions('@ali', v)).toBe('<@1>')
    expect(encodeMentions('@alişx', v)).toBe('@alişx')
  })
})

describe('adjacent mentions and what comes before', () => {
  const us = [u('3', 'Ali', 'ali'), u('1', 'Ergin Eker', 'ergin.eker'), u('2', 'Bob')]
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
