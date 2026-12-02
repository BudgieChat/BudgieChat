import { describe, expect, it } from 'vitest'
import { marksAt, toggleMark, type Mark } from '../../src/core/marks'

// | marks the selection in these strings: "a|b|c" has b selected, "a|c" a cursor
function parse(s: string): [string, number, number] {
  const a = s.indexOf('|')
  const b = s.indexOf('|', a + 1)

  if (b < 0) return [s.replace('|', ''), a, a]

  return [s.replace(/\|/g, ''), a, b - 1]
}

function show(r: { text: string; start: number; end: number }): string {
  const { text: t, start: s, end: e } = r

  return s === e
    ? t.slice(0, s) + '|' + t.slice(s)
    : `${t.slice(0, s)}|${t.slice(s, e)}|${t.slice(e)}`
}

const apply = (s: string, m: Mark) => {
  const [t, a, b] = parse(s)

  return show(toggleMark(t, a, b, m))
}
const lit = (s: string) => {
  const [t, a, b] = parse(s)

  return [...marksAt(t, a, b)].sort()
}

describe('inline marks', () => {
  it('wraps the selection and keeps it selected', () => {
    expect(apply('after |lunch| ok', 'bold')).toBe('after |**lunch**| ok')
    expect(apply('after |lunch| ok', 'italic')).toBe('after |*lunch*| ok')
    expect(apply('after |lunch| ok', 'strike')).toBe('after |~~lunch~~| ok')
    expect(apply('after |lunch| ok', 'code')).toBe('after |`lunch`| ok')
  })

  it('takes the marks off on a second click, selected or just outside', () => {
    expect(apply('after |**lunch**| ok', 'bold')).toBe('after |lunch| ok')
    expect(apply('after **|lunch|** ok', 'bold')).toBe('after |lunch| ok')
    expect(apply('after ~~|lunch|~~ ok', 'strike')).toBe('after |lunch| ok')
    expect(apply('after |`lunch`| ok', 'code')).toBe('after |lunch| ok')
  })

  it('leaves spaces out of the marks', () => {
    expect(apply('|lunch |ok', 'bold')).toBe('|**lunch**| ok')
  })

  it('puts the cursor between the marks with nothing selected', () => {
    expect(apply('a |', 'bold')).toBe('a **|**')
    expect(apply('a **|**', 'bold')).toBe('a |')
  })

  it('tells bold and italic apart', () => {
    expect(apply('|**x**|', 'italic')).toBe('|***x***|')
    expect(apply('|***x***|', 'italic')).toBe('|**x**|')
    expect(apply('|***x***|', 'bold')).toBe('|*x*|')
    expect(apply('|*x*|', 'bold')).toBe('|***x***|')
  })
})

describe('code', () => {
  it('uses a block for more than one line, on lines of its own', () => {
    expect(apply('see |a\nb| ok', 'code')).toBe('see \n|```\na\nb\n```|\n ok')
    expect(apply('|```\na\nb\n```|', 'code')).toBe('|a\nb|')
  })
})

describe('links', () => {
  it('leaves the part to write selected', () => {
    expect(apply('|lunch|', 'link')).toBe('[lunch](|url|)')
    expect(apply('|', 'link')).toBe('[|text|](url)')
    expect(apply('|https://a.io/x|', 'link')).toBe('[|link|](https://a.io/x)')
  })

  it('takes a selected link back to its text', () => {
    expect(apply('|[lunch](https://a.io)|', 'link')).toBe('|lunch|')
  })
})

describe('lines', () => {
  it('adds and takes off a prefix on every selected line', () => {
    expect(apply('|a\nb|', 'quote')).toBe('|> a\n> b|')
    expect(apply('|> a\n> b|', 'quote')).toBe('|a\nb|')
    expect(apply('|a\nb|', 'list')).toBe('|- a\n- b|')
    expect(apply('|a\nb|', 'numbered')).toBe('|1. a\n2. b|')
    expect(apply('|1. a\n2. b|', 'numbered')).toBe('|a\nb|')
  })

  it('takes the whole line for a cursor, and moves the cursor with it', () => {
    expect(apply('x\nab|c\ny', 'quote')).toBe('x\n> ab|c\ny')
    expect(apply('x\n> ab|c\ny', 'quote')).toBe('x\nab|c\ny')
    expect(apply('|', 'list')).toBe('- |')
  })

  it('turns one kind into another, skips empty lines', () => {
    expect(apply('|- a\n- b|', 'numbered')).toBe('|1. a\n2. b|')
    expect(apply('|a\n\nb|', 'list')).toBe('|- a\n\n- b|')
  })

  it('does not take the line after a selected line break', () => {
    expect(apply('|a\n|b', 'quote')).toBe('|> a|\nb')
  })
})

describe('marksAt', () => {
  it('lights what the selection has', () => {
    expect(lit('after |lunch|')).toEqual([])
    expect(lit('after |**lunch**|')).toEqual(['bold'])
    expect(lit('after **|lunch|**')).toEqual(['bold'])
    expect(lit('|***x***|')).toEqual(['bold', 'italic'])
    expect(lit('*|x|*')).toEqual(['italic'])
    expect(lit('|[a](b)|')).toEqual(['link'])
    expect(lit('> a|b')).toEqual(['quote'])
    expect(lit('|- a\n- b|')).toEqual(['list'])
    expect(lit('1. a|')).toEqual(['numbered'])
    expect(lit('|```\na\n```|')).toEqual(['code'])
  })
})
