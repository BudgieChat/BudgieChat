// Mentions: nick vs exact nickless name, joiner after mention.
import { describe, expect, test } from 'vitest'
import { decodeMentions, encodeMentions, mentionLabel, typedMention } from '../../src/core/text'

const u = (id: string, display_name: string, nick: string | null = null) => ({
  id,
  display_name,
  nick,
})

const J = '⁠'

describe('nick vs exact nickless name', () => {
  const us = [u('1', 'Ali Veli', 'ali'), u('2', 'Ali')]

  test('a hand typed name as long as the nick goes to the nick, the joiner form to the nickless person', () => {
    expect(encodeMentions('@Ali hi', us)).toBe('<@1> hi')
    expect(encodeMentions('@ali hi', us)).toBe('<@1> hi')
    expect(encodeMentions('hi @Ali', us)).toBe('hi <@1>')
    expect(encodeMentions('(@Ali)', us)).toBe('(<@1>)')
    expect(encodeMentions('@Ali, @ali, @Ali.', us)).toBe('<@1>, <@1>, <@1>.')
    expect(encodeMentions(`@${J}Ali hi`, us)).toBe('<@2> hi')
    expect(encodeMentions(`(@${J}Ali), @ali, @${J}Ali.`, us)).toBe('(<@2>), <@1>, <@2>.')
  })
  test('other casings are not the exact name, so the nick wins', () => {
    expect(encodeMentions('@ALI', us)).toBe('<@1>')
    expect(encodeMentions('@aLi', us)).toBe('<@1>')
  })
  test('name as long as the nick needed: shorter name does not steal', () => {
    const v = [u('1', 'X', 'ergin.eker'), u('2', 'Ergin')]

    expect(encodeMentions('@Ergin.Eker', v)).toBe('<@1>')
    expect(encodeMentions('@Ergin', v)).toBe('<@2>') // no nick "ergin": plain name match
  })
  test('equal length name loses to the nick in any casing; the joiner form reaches the name', () => {
    const v = [u('1', 'X', 'ali'), u('2', 'Ali')]

    expect(encodeMentions('@Ali', v)).toBe('<@1>')
    expect(encodeMentions(`@${J}Ali`, v)).toBe('<@2>')
    const w = [u('1', 'X', 'ali'), u('2', 'ALI')]

    expect(encodeMentions('@Ali', w)).toBe('<@1>')
    expect(encodeMentions('@ALI', w)).toBe('<@1>')
    expect(encodeMentions(`@${J}ALI`, w)).toBe('<@2>')
    expect(encodeMentions(`@${J}Ali`, w)).toBe('@Ali') // casing must be exact after the joiner; a stray joiner is dropped
  })
  test('longer nickless name that starts with the nick wins only when written in full', () => {
    const v = [u('1', 'X', 'ali'), u('2', 'Ali Veli')]

    expect(encodeMentions('@Ali Veli hi', v)).toBe('<@2> hi')
    expect(encodeMentions('@Ali hi', v)).toBe('<@1> hi')
    expect(encodeMentions('@Ali Velix', v)).toBe('<@1> Velix')
  })
  test('a nickless name that is all lowercase like the nick still loses to the nick', () => {
    const v = [u('1', 'X', 'ali'), u('2', 'ali')]

    expect(encodeMentions('@ali', v)).toBe('<@1>')
  })
  test('a person with a nick never matches by name', () => {
    const v = [u('1', 'Ali Veli', 'ali')]

    expect(encodeMentions('@Ali Veli', v)).toBe('<@1> Veli')
  })
  test('nick before name and punctuation still hold', () => {
    const v = [u('1', 'Ergin Eker', 'ergin.eker'), u('2', 'Ergin Y', 'ergin'), u('3', 'Ergin')]

    expect(encodeMentions('@ergin', v)).toBe('<@2>')
    expect(encodeMentions('@Ergin.Eker', v)).toBe('<@1>')
    expect(encodeMentions('@ergin.ekerx', v)).toBe('@ergin.ekerx')
  })
  test('turkish and look-alike letters do not trigger the nick', () => {
    const v = [u('1', 'X', 'ali'), u('2', 'Kerem', 'kerem')]

    expect(encodeMentions('@alı', v)).toBe('@alı')
    expect(encodeMentions('@Alİ', v)).toBe('@Alİ')
    expect(encodeMentions('@Kerem', v)).toBe('@Kerem') // Kelvin sign
  })
  test('code spans stay untouched', () => {
    expect(encodeMentions('`@Ali` @Ali', us)).toBe('`@Ali` <@1>')
    expect(encodeMentions(`\`@${J}Ali\` @${J}Ali`, us)).toBe(`\`@${J}Ali\` <@2>`)
  })
  test('nickless name only, no nick users, unchanged behaviour', () => {
    expect(encodeMentions('@Ali', [u('2', 'Ali')])).toBe('<@2>')
    expect(encodeMentions('@ali', [u('2', 'Ali')])).toBe('@ali') // case sensitive name
  })
})

describe('typedMention', () => {
  test('nick as is, nickless name behind the joiner', () => {
    expect(typedMention('ali', 'Ali V')).toBe('ali')
    expect(typedMention(null, 'Ali')).toBe(J + 'Ali')
    expect(typedMention(undefined, 'Ali')).toBe(J + 'Ali')
  })
  test('edit round trip of a nickless name that equals another nick, with trailing mark or letter', () => {
    const v = [u('1', 'Ali V', 'ali'), u('2', 'Ali')]
    const l = (id: string) => {
      const x = v.find((y) => y.id === id)

      return typedMention(x?.nick, mentionLabel(x))
    }
    const shown = decodeMentions('<@2>', l)

    expect(shown).toBe(`@${J}Ali`)
    expect(encodeMentions(shown, v)).toBe('<@2>')
  })
  test('combining mark after a mention is glued and gets the joiner (nick, name, here)', () => {
    const v = [u('1', 'X', 'ali'), u('2', 'Bob')]
    const l = (id: string) => mentionLabel(v.find((y) => y.id === id))

    expect(decodeMentions('<@1>\u0301x', l)).toBe(`@ali${J}\u0301x`)
    expect(decodeMentions('<!here>\u0301', l)).toBe(`@here${J}\u0301`)
    expect(encodeMentions('@ali\u0301', v)).toBe('@ali\u0301')
    expect(encodeMentions('@Bob\u0301', v)).toBe('@Bob\u0301')
    expect(encodeMentions('@here\u0301', v)).toBe('@here\u0301')
  })
  test('joiner inside a code span survives in encode', () => {
    const v = [u('1', 'X', 'ali')]

    expect(encodeMentions(`\`a${J}b\` c${J}d @ali`, v)).toBe(`\`a${J}b\` cd <@1>`)
  })
})

describe('joiner after mention', () => {
  const us = [u('3', 'Ali', 'ali'), u('1', 'Ergin Eker', 'ergin.eker'), u('2', 'Bob')]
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
    expect(dec('<@2>İstanbul')).toBe(`@Bob${J}İstanbul`)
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
  test('nickless Ali with nick ali: edit round trip', () => {
    const v = [u('1', 'Ali V', 'ali'), u('2', 'Ali')]
    const l = (id: string) => {
      const x = v.find((y) => y.id === id)

      return typedMention(x?.nick, mentionLabel(x))
    }

    for (const b of ['<@2>', '<@2>.x', '<@2>x', '<@1>.x', '<@2>, <@1>', '<@2><@1>'])
      expect(encodeMentions(decodeMentions(b, l), v), b).toBe(b)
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
