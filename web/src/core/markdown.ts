// Turns a message body into the tree Rendered draws. Only a Slack like subset:
// bold, italic, strike, inline code, fenced code, quote, lists and links.
// Headings, rules, tables, indented code and html stay plain text.
import { Lexer, Tokenizer, type Token, type Tokens } from 'marked'
import type { Block, Inline } from './types'

// A paragraph ends only at a blank line, a quote, a fence or a list. marked's own
// also ends at lines that look like a heading, rule, table or html, <!here> too.
const PARAGRAPH =
  /^([^\n]+(?:\n(?! {0,3}>| {0,3}(?:`{3,}(?=[^`\n]*(?:\n|$))|~~~)[^\n]*(?:\n|$)| {0,3}(?:[*+-]|1[.)])[ \t]+[^ \t\n]|[ \t]+\n)[^\n]+)*)/

// MAX_MARKS is how many *, _ and ~ a paragraph may have and still be parsed:
// marked's emphasis takes time quadratic in them, and a message of nothing
// else would freeze every tab that draws it. The server's internal/markdown
// has the same limit; past it a paragraph shows as written, mentions included.
const MAX_MARKS = 300

// LONG_RUN: a run this long without a space, tab or line break also keeps the paragraph
// as written; marked's inline lexer is slow on long runs of some marks (!, a@a). Same
// limit as the server's, counted in characters like there.
const LONG_RUN = 2000

const longRun = (s: string) =>
  s.split(/[ \t\r\n]+/).some((w) => w.length >= LONG_RUN && [...w].length >= LONG_RUN)

function inline(lexer: Lexer, s: string): Token[] {
  if ((s.match(/[*_~]/g)?.length ?? 0) <= MAX_MARKS && !longRun(s)) return lexer.inline(s)

  return s.split('\n').flatMap((v, i): Token[] =>
    i
      ? [
          { type: 'br', raw: '\n' },
          { type: 'text', raw: v, text: v },
        ]
      : [{ type: 'text', raw: v, text: v }],
  )
}

class Subset extends Tokenizer {
  paragraph(src: string): Tokens.Paragraph | undefined {
    const m = PARAGRAPH.exec(src)

    if (m) return { type: 'paragraph', raw: m[0], text: m[1], tokens: inline(this.lexer, m[1]) }
  }
  text(src: string): Tokens.Text | undefined {
    const m = this.rules.block.text.exec(src)

    if (m) return { type: 'text', raw: m[0], text: m[0], tokens: inline(this.lexer, m[0]) }
  }
  heading() {
    return undefined
  }
  lheading() {
    return undefined
  }
  hr() {
    return undefined
  }
  table() {
    return undefined
  }
  html() {
    return undefined
  }
  code() {
    return undefined // indented code; fences are fine
  }
  tag() {
    return undefined
  }
}

// breaks: every new line is a br, like the server's tree
const options = { gfm: true, breaks: true, tokenizer: new Subset() }

// quotes, lists and marks deeper than this lose the wrapper and keep their content
const MAX_DEPTH = 16
const MENTION = /<@(\d+)>|<!(channel|here)>/g

export function parse(body: string): Block[] {
  let toks: Token[]

  try {
    toks = new Lexer(options).lex(body)
  } catch {
    // thousands of nested quotes overflow the stack; show the body as written
    return [
      {
        t: 'p',
        c: join(
          body
            .split('\n')
            .flatMap((v, i): Inline[] =>
              i ? [{ t: 'br' }, { t: 'text', v }] : [{ t: 'text', v }],
            ),
        ),
      },
    ]
  }

  return blocks(toks, 0)
}

function nest<T extends Block | Inline>(out: T[], n: T & { c: T[] }, depth: number) {
  if (depth < MAX_DEPTH) out.push(n)
  else out.push(...n.c)
}

function blocks(toks: Token[], depth: number): Block[] {
  const out: Block[] = []
  let box = '' // a task list's [ ] goes in front of the item's text

  for (const t of toks) {
    switch (t.type) {
      case 'paragraph':
      case 'text': // text is a tight list item's
        out.push({
          t: 'p',
          c: join([
            ...(box ? [{ t: 'text', v: box } as Inline] : []),
            ...inlines(t.tokens ?? [], depth + 1),
          ]),
        })
        box = ''
        break
      case 'checkbox':
        box = t.checked ? '[x] ' : '[ ] '
        break

      case 'code': {
        const lang = (t.lang ?? '').split(/\s/)[0]

        out.push(lang ? { t: 'pre', lang, v: t.text } : { t: 'pre', v: t.text })
        break
      }

      case 'blockquote':
        nest(out, { t: 'quote', c: blocks(t.tokens ?? [], depth + 1) }, depth)
        break

      case 'list': {
        const c: Block[] = []

        for (const item of (t as Tokens.List).items)
          nest(c, { t: 'li', c: blocks(item.tokens, depth + 2) }, depth + 1)

        if (!t.ordered) nest(out, { t: 'ul', c }, depth)
        else if (t.start === 1 || t.start === '') nest(out, { t: 'ol', c }, depth)
        else nest(out, { t: 'ol', start: t.start, c }, depth)

        break
      }
    }
  }

  return out
}

function inlines(toks: Token[], depth: number): Inline[] {
  const out: Inline[] = []

  for (const t of toks) {
    switch (t.type) {
      case 'text': // as written: &#60; stays text, as on the server, not a < that starts a mention
        out.push({ t: 'text', v: t.raw })
        break
      case 'escape':
        out.push({ t: 'text', v: t.text })
        break
      case 'br':
        out.push({ t: 'br' })
        break
      case 'codespan':
        out.push({ t: 'code', v: t.text })
        break
      case 'em':
        nest(out, { t: 'i', c: inlines(t.tokens ?? [], depth + 1) }, depth)
        break
      case 'strong':
        nest(out, { t: 'b', c: inlines(t.tokens ?? [], depth + 1) }, depth)
        break
      case 'del':
        nest(out, { t: 's', c: inlines(t.tokens ?? [], depth + 1) }, depth)
        break
      case 'link':
        link(out, t.href, inlines(t.tokens ?? [], depth + 1), depth)
        break
      case 'image': // no inline images; shown as a link, its mentions too, as the server finds them
        link(out, t.href, join([{ t: 'text', v: t.text }]), depth)
        break
    }
  }

  return join(out)
}

// link keeps only http, https and mailto links; a dropped one keeps its text.
function link(out: Inline[], href: string, c: Inline[], depth: number) {
  if (/^(https?|mailto):/i.test(href)) nest(out, { t: 'a', href, c }, depth)
  else out.push(...c)
}

// join merges text pieces next to each other, then splits out <@id>, <!channel> and <!here>.
function join(nodes: Inline[]): Inline[] {
  const out: Inline[] = []

  for (const n of nodes) {
    const last = out.at(-1)

    if (n.t === 'text' && last?.t === 'text') last.v += n.v
    else out.push(n.t === 'text' ? { ...n } : n)
  }

  return out.flatMap((n) => (n.t === 'text' ? mentions(n.v) : [n]))
}

function mentions(s: string): Inline[] {
  const out: Inline[] = []
  let last = 0

  for (const m of s.matchAll(MENTION)) {
    if (m.index > last) out.push({ t: 'text', v: s.slice(last, m.index) })

    out.push({ t: 'mention', v: m[1] ?? m[2] })
    last = m.index + m[0].length
  }

  if (last < s.length) out.push({ t: 'text', v: s.slice(last) })

  return out
}

// mentioned lists who a tree mentions, in order, repeats included. Code has no mentions.
export function mentioned(blocks: Block[]): { users: string[]; channel: boolean; here: boolean } {
  const r = { users: [] as string[], channel: false, here: false }
  const walk = (nodes: (Block | Inline)[]) => {
    for (const n of nodes) {
      if (n.t === 'mention') {
        if (n.v === 'channel' || n.v === 'here') r[n.v] = true
        else r.users.push(n.v)
      }

      if ('c' in n) walk(n.c)
    }
  }

  walk(blocks)

  return r
}
