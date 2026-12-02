import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { mentioned, parse } from '../../src/core/markdown'
import type { Block, Inline } from '../../src/core/types'

// shared with the server: it checks the mentions, this checks the tree too
const cases: { in: string; tree: Block[]; mentions: ReturnType<typeof mentioned> }[] = JSON.parse(
  readFileSync(new URL('../../../internal/markdown/testdata/cases.json', import.meta.url), 'utf8'),
)

describe('parse', () => {
  it.each(cases)('$in', (c) => {
    const tree = parse(c.in)

    expect(tree).toEqual(c.tree)
    expect(mentioned(tree)).toEqual(c.mentions)
  })

  it('caps the depth and keeps the text', () => {
    const depth = (nodes: (Block | Inline)[]): number =>
      Math.max(0, ...nodes.map((n) => 1 + ('c' in n ? depth(n.c) : 0)))

    for (const body of [
      '>'.repeat(5000) + ' deep *x*', // too deep for marked: plain text
      '>'.repeat(90) + ' deep *x*',
      '- '.repeat(40) + 'deep *x*',
      '*a _'.repeat(200) + 'deep x' + '_ a*'.repeat(200),
      '!['.repeat(200) + 'deep x' + '](https://a.b)'.repeat(200),
    ]) {
      const tree = parse(body)

      expect(depth(tree)).toBeLessThanOrEqual(18)
      expect(JSON.stringify(tree)).toContain('deep')
    }
  })
})

// a long run without a space stays plain, and stays fast
describe('long runs', () => {
  const ms = (f: () => unknown) => {
    const t = performance.now()

    f()

    return performance.now() - t
  }
  const text = (tree: Block[]) => JSON.stringify(tree)
  const has = (n: unknown, t: string): boolean =>
    Array.isArray(n)
      ? n.some((x) => has(x, t))
      : !!n &&
        typeof n === 'object' &&
        ((n as { t?: string }).t === t || has((n as { c?: unknown }).c, t))

  it.each([
    ['bangs', '!'.repeat(20000)],
    ['mention-ish', 'a'.repeat(19998) + '@a'],
    ['link openers', '['.repeat(20000)],
    ['backticks', '`'.repeat(20000)],
    ['brackets and parens', '[a]('.repeat(5000)],
  ])('%s finish fast', (_, body) => {
    expect(ms(() => parse(body))).toBeLessThan(50)
    expect(ms(() => mentioned(parse(body)))).toBeLessThan(50)
  })

  it('a run at the limit is plain text, one below it still has marks', () => {
    const at = '*' + 'x'.repeat(1998) + '*' // 2000 chars, no space
    const below = '*' + 'x'.repeat(1997) + '*' // 1999

    expect(has(parse(at), 'i')).toBe(false)
    expect(text(parse(at))).toContain('xxxx')
    expect(has(parse(below), 'i')).toBe(true)
  })

  it('the limit counts characters, not UTF-16 units', () => {
    // 1000 emoji are 2000 units but 1000 characters: still parsed
    const emoji = '*' + '\u{1F600}'.repeat(1000) + '*'

    expect(has(parse(emoji), 'i')).toBe(true)
    const many = '*' + '\u{1F600}'.repeat(2000) + '*'

    expect(has(parse(many), 'i')).toBe(false)
  })

  // what the server's webhook formatter stores for mention tricks (internal/server
  // TestHookNoMention); none of it may read as a mention here either
  it.each([
    '@2',
    '@2\\>',
    '\\@2',
    '\\@2',
    '@2',
    'x',
    '@2',
    '&#60;@2&#62;',
    '&#x3c;@2&#x3e;',
    '!channel\\>',
    'here',
    '@everyone',
    '%20@2',
    '@ 2>',
    '\\@2\\>>>',
    '\\@2>\\',
    '\\\\\\\\@2\\\\',
    '[]%28javascript:x%29@2',
    '![](javascript:x)@2>',
    '@1[](javascript:x)2>',
    '****!here',
    '**\\[\\](javascript:x)@2>** commented on [#1 \\[\\](javascript:x)@2>](https://g.io/c) in \\[\\](javascript:x)@2>\n> [](javascript:x)@2>',
    '**!\\[\\](javascript:x)@2>** commented on [#1 !\\[\\](javascript:x)@2>](https://g.io/c) in !\\[\\](javascript:x)@2>\n> ![](javascript:x)@2>',
    '**@1\\[\\](javascript:x)2>** commented on [#1 @1\\[\\](javascript:x)2>](https://g.io/c) in @1\\[\\](javascript:x)2>\n> @1[](javascript:x)2>',
    '**\\*\\*\\*\\*!here>** commented on [#1 \\*\\*\\*\\*!here>](https://g.io/c) in \\*\\*\\*\\*!here>\n> **<**!here>',
  ])('webhook body %j mentions no one', (s) => {
    expect(mentioned(parse(s))).toEqual({ users: [], channel: false, here: false })
  })

  it('a long run keeps the mentions of the paragraph', () => {
    const tree = parse('hi <@7> ' + '!'.repeat(2500) + ' <@8> and <!channel>')

    expect(mentioned(tree)).toEqual({ users: ['7', '8'], channel: true, here: false })
  })

  it('a long run is split by tab and newline too, and each side counts alone', () => {
    const half = 'y'.repeat(1500)

    for (const sep of [' ', '\t', '\n', '\r\n']) {
      expect(has(parse(`*${half}*${sep}*${half}*`), 'i')).toBe(true)
    }
  })

  it('a 1500 character url is still a link', () => {
    const url = 'https://example.com/' + 'a'.repeat(1480)

    expect(has(parse(`see <${url}> now`), 'a')).toBe(true)
    expect(has(parse(`see [x](${url}) now`), 'a')).toBe(true)
  })

  it('other paragraphs of the same message keep their marks', () => {
    const tree = parse('**bold**\n\n' + '!'.repeat(3000) + '\n\n_it_')

    expect(has(tree, 'b')).toBe(true)
    expect(has(tree, 'i')).toBe(true)
  })

  it('code blocks and quotes with a long run do not lose the block', () => {
    expect(parse('```\n' + 'z'.repeat(5000) + '\n```')).toEqual([{ t: 'pre', v: 'z'.repeat(5000) }])
    expect(parse('> ' + 'q'.repeat(5000))[0].t).toBe('quote')
  })

  it('a slow input comes back as written', () => {
    for (const s of ['!'.repeat(20000), 'a'.repeat(19998) + '@a']) {
      expect(parse(s)).toEqual([{ t: 'p', c: [{ t: 'text', v: s }] }])
    }

    const at = '*' + 'a'.repeat(1998) + '*'

    expect(parse(at)).toEqual([{ t: 'p', c: [{ t: 'text', v: at }] }])
  })

  it('a paragraph kept as written loses its marks but not its mentions', () => {
    const tree = parse('**b** ' + 'a'.repeat(2500) + ' <@7> <!here>')

    expect(mentioned(tree)).toEqual({ users: ['7'], channel: false, here: true })
    expect(has(tree, 'b')).toBe(false)
  })

  it('other white space is part of the run, like on the server', () => {
    expect(has(parse('*' + 'a'.repeat(1500) + ' ' + 'a'.repeat(1500) + '*'), 'i')).toBe(false)
    expect(has(parse('*' + 'İ'.repeat(1998) + '*'), 'i')).toBe(false)
  })

  it('a bare 1500 character url is still a link', () => {
    expect(has(parse('see https://a.b/' + 'x'.repeat(1488)), 'a')).toBe(true)
  })

  it('each list item counts alone', () => {
    expect(has(parse('- *a*\n- ' + 'z'.repeat(2500)), 'i')).toBe(true)
  })
})
