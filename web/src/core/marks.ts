// Bold, italic and the rest in the message box. The box stays plain text: these
// add or take off the marks the server reads, around the selection.
export type Mark = 'bold' | 'italic' | 'strike' | 'link' | 'code' | 'quote' | 'list' | 'numbered'

export interface Edit {
  text: string
  start: number
  end: number
}

const INLINE = { bold: '**', italic: '*', strike: '~~', code: '`' }
const LINE = { quote: /^> ?/, list: /^[-*+] /, numbered: /^\d+[.)] / }
const FENCE = '```'
const LINK = /^\[([^\]]*)\]\(([^)]*)\)$/

// a double click on Windows takes the space after the word too; marks around it do nothing
function trimmed(text: string, start: number, end: number): [number, number] {
  let [s, e] = [start, end]

  while (s < e && /\s/.test(text[s])) s++

  while (e > s && /\s/.test(text[e - 1])) e--

  return s === e ? [start, start] : [s, e]
}

// how many stars are at each end of a run; **** alone is an empty bold
function stars(run: string): number {
  const n = /^\*+/.exec(run)?.[0].length ?? 0

  if (n === run.length) return Math.floor(n / 2)

  return Math.min(n, /\*+$/.exec(run)?.[0].length ?? 0)
}

// the selection with the marks right outside it
function region(text: string, s: number, e: number, mark: string): [number, number] {
  if (mark === '*' || mark === '**') {
    while (text[s - 1] === '*') s--

    while (text[e] === '*') e++

    return [s, e]
  }

  const n = mark.length

  return text.slice(s - n, s) === mark && text.slice(e, e + n) === mark ? [s - n, e + n] : [s, e]
}

function hasInline(run: string, mark: string): boolean {
  if (mark === '**') return stars(run) >= 2

  if (mark === '*') return stars(run) % 2 === 1

  return run.length >= mark.length * 2 && run.startsWith(mark) && run.endsWith(mark)
}

function toggleInline(text: string, start: number, end: number, mark: string): Edit {
  const [s0, e0] = trimmed(text, start, end)
  const [s, e] = region(text, s0, e0, mark)
  const run = text.slice(s, e)
  const n = mark.length

  if (hasInline(run, mark)) {
    const inner = run.slice(n, run.length - n)

    return { text: text.slice(0, s) + inner + text.slice(e), start: s, end: s + inner.length }
  }

  const out = mark + run + mark
  const caret = s + n // nothing selected: the cursor lands between the marks

  return {
    text: text.slice(0, s) + out + text.slice(e),
    start: run ? s : caret,
    end: run ? s + out.length : caret,
  }
}

function toggleCode(text: string, start: number, end: number): Edit {
  const [s, e] = trimmed(text, start, end)
  const run = text.slice(s, e)

  if (run.startsWith(FENCE + '\n') && run.endsWith('\n' + FENCE)) {
    const inner = run.slice(FENCE.length + 1, run.length - FENCE.length - 1)

    return { text: text.slice(0, s) + inner + text.slice(e), start: s, end: s + inner.length }
  }

  if (!run.includes('\n')) return toggleInline(text, start, end, '`')

  // a fence needs lines of its own
  const before = s > 0 && text[s - 1] !== '\n' ? '\n' : ''
  const after = e < text.length && text[e] !== '\n' ? '\n' : ''
  const out = `${FENCE}\n${run}\n${FENCE}`
  const from = s + before.length

  return {
    text: text.slice(0, s) + before + out + after + text.slice(e),
    start: from,
    end: from + out.length,
  }
}

function toggleLink(text: string, start: number, end: number): Edit {
  const [s, e] = trimmed(text, start, end)
  const run = text.slice(s, e)
  const on = LINK.exec(run)

  if (on) {
    return { text: text.slice(0, s) + on[1] + text.slice(e), start: s, end: s + on[1].length }
  }

  // the part still to write stays selected
  if (/^https?:\/\/\S+$/.test(run)) {
    const out = `[link](${run})`

    return { text: text.slice(0, s) + out + text.slice(e), start: s + 1, end: s + 5 }
  }

  const label = run || 'text'
  const out = `[${label}](url)`
  const from = run ? s + label.length + 3 : s + 1
  const to = run ? from + 3 : s + 1 + label.length

  return { text: text.slice(0, s) + out + text.slice(e), start: from, end: to }
}

function lineBounds(text: string, start: number, end: number): [number, number] {
  const from = text.lastIndexOf('\n', start - 1) + 1
  // a selection that ends right after a line break does not take the next line
  const last = end > start && text[end - 1] === '\n' ? end - 1 : end
  const to = text.indexOf('\n', last)

  return [from, to < 0 ? text.length : to]
}

function hasLines(lines: string[], rule: RegExp): boolean {
  const filled = lines.filter((l) => l.trim())

  return filled.length > 0 && filled.every((l) => rule.test(l))
}

function toggleLines(text: string, start: number, end: number, mark: keyof typeof LINE): Edit {
  const [from, to] = lineBounds(text, start, end)
  const lines = text.slice(from, to).split('\n')
  const on = hasLines(lines, LINE[mark])
  let n = 0
  const next = lines.map((line) => {
    if (on) return line.replace(LINE[mark], '')

    if (!line.trim() && lines.length > 1) return line

    // a list turns into the other list, or a quote into a list, without two prefixes
    const bare = line.replace(LINE.quote, '').replace(LINE.list, '').replace(LINE.numbered, '')

    n++

    return (mark === 'quote' ? '> ' : mark === 'list' ? '- ' : `${n}. `) + bare
  })
  const out = next.join('\n')
  const whole = text.slice(0, from) + out + text.slice(to)

  if (start === end) {
    const caret = Math.max(from, start + (next[0].length - lines[0].length))

    return { text: whole, start: caret, end: caret }
  }

  return { text: whole, start: from, end: from + out.length }
}

export function toggleMark(text: string, start: number, end: number, mark: Mark): Edit {
  if (mark === 'link') return toggleLink(text, start, end)

  if (mark === 'code') return toggleCode(text, start, end)

  if (mark === 'quote' || mark === 'list' || mark === 'numbered')
    return toggleLines(text, start, end, mark)

  return toggleInline(text, start, end, INLINE[mark])
}

// marksAt says which buttons are lit for this selection.
export function marksAt(text: string, start: number, end: number): Set<Mark> {
  const on = new Set<Mark>()
  const [s0, e0] = trimmed(text, start, end)

  for (const mark of ['bold', 'italic', 'strike', 'code'] as const) {
    const [s, e] = region(text, s0, e0, INLINE[mark])

    if (hasInline(text.slice(s, e), INLINE[mark])) on.add(mark)
  }

  const selected = text.slice(s0, e0)

  if (selected.startsWith(FENCE + '\n') && selected.endsWith('\n' + FENCE)) on.add('code')

  if (LINK.test(selected)) on.add('link')

  const [from, to] = lineBounds(text, start, end)
  const lines = text.slice(from, to).split('\n')

  for (const mark of ['quote', 'list', 'numbered'] as const) {
    if (hasLines(lines, LINE[mark])) on.add(mark)
  }

  return on
}
