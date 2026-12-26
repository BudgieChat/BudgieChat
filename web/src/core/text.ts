// Pure helpers for message text: mentions in the composer and plain text for notifications.
import type { Block, Inline } from './types'

interface Named {
  id: string
  display_name: string
  nick?: string | null
}

const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

// Code spans and blocks; mentions inside them stay as they are.
const CODE = /(```[\s\S]*?(?:```|$)|`[^`\n]*`)/

// encodeMentions turns "@ada.l", "@channel" and "@here" into the server's <@id>,
// <!channel> and <!here>. Nicks match in any case. A nick ends where no letter,
// digit, _ or ".letter" follows: "@ada." is ada, "@ada.lx" and "@adaş" are nobody.
// Longer nicks go first, so "@ada.l" wins over "@ada". People without a nick
// (bots) cannot be mentioned.
export function encodeMentions(text: string, users: Named[]): string {
  const nicked = users.filter((u) => u.nick).sort((a, b) => b.nick!.length - a.nick!.length)
  const parts = text.split(CODE)

  for (let i = 0; i < parts.length; i += 2) {
    let s = parts[i]

    for (const u of nicked) {
      // no 'u' flag: with 'i' it would match the Kelvin sign as k; the end check is below
      const re = new RegExp(`(^|[\\s(\u2060])@${escape(u.nick!)}`, 'gi')

      s = s.replace(re, (m, pre: string, at: number, all: string) =>
        /^\.?[\p{L}\p{M}\p{N}_]/u.test(all.slice(at + m.length)) ? m : `${pre}<@${u.id}>`,
      )
    }

    // drop the joiners decodeMentions puts in, code keeps its own
    parts[i] = s
      .replace(/(^|[\s(\u2060])@(channel|here)(?![\p{L}\p{M}\p{N}_])/gu, '$1<!$2>')
      .replace(/\u2060/g, '')
  }

  return parts.join('')
}

// ponytail: a U+2060 the user typed is dropped too, nobody types it
const JOINER = '\u2060'

// mentionLabel is how a person reads in a message: @nick, or the name without one.
export function mentionLabel(u: Named | undefined): string {
  return u ? (u.nick ?? u.display_name) : 'Unknown'
}

// rowMention is what picking a popup row writes: channel and here stay plain so
// encodeMentions turns them into <!channel> and <!here>.
export function rowMention(r: MentionRow): string {
  return r.nick ?? r.name
}

export interface MentionRow {
  id: string // '' for channel and here
  name: string
  nick: string | null
}

// searchKey is text as a search compares it: no case, no accents, and ı is an i
const searchKey = (s: string) =>
  s.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase().replaceAll('ı', 'i')

// mentionRows is the @ popup: people whose nick or any word of their name starts
// with the query, then channel and here. People without a nick cannot be mentioned,
// so they are not listed.
export function mentionRows(users: Named[], query: string): MentionRow[] {
  const q = searchKey(query)
  const rows: MentionRow[] = []

  for (const u of users) {
    if (!u.nick) continue

    const name = searchKey(u.display_name)

    if (
      u.nick.startsWith(q) ||
      name.startsWith(q) ||
      name.split(/\s+/).some((w) => w.startsWith(q))
    ) {
      rows.push({ id: u.id, name: u.display_name, nick: u.nick })
    }
  }

  for (const name of ['channel', 'here']) {
    if (name.startsWith(q)) rows.push({ id: '', name, nick: null })
  }

  return rows.slice(0, 8)
}

// decodeMentions is the other way, for editing a message.
// A letter or ".letter" right after a mention gets an invisible word joiner in between,
// so "@ali.thanks" still saves as ali and not as a nick "ali.thanks".
// Same before it when no space or "(" comes first, so "<@3><@1>" keeps both.
export function decodeMentions(body: string, nameOf: (id: string) => string): string {
  return body.replace(
    /<(?:@(\d+)|!(channel|here))>(?=(\.?[\p{L}\p{M}\p{N}_])?)/gu,
    (_, id, all, glue, at: number) =>
      (at > 0 && !/[\s(]/.test(body[at - 1]) ? JOINER : '') +
      '@' +
      (id ? nameOf(id) : all) +
      (glue ? JOINER : ''),
  )
}

// mentionText is how a mention node reads: a user's current name, @channel or @here.
export function mentionText(v: string, nameOf: (id: string) => string): string {
  return '@' + (v === 'channel' || v === 'here' ? v : nameOf(v))
}

// mentionsMe tells if a message calls me: @me, @channel or @here.
export function mentionsMe(blocks: Block[], myId: string): boolean {
  const inline = (nodes: Inline[]): boolean =>
    nodes.some((n) =>
      n.t === 'mention'
        ? n.v === myId || n.v === 'channel' || n.v === 'here'
        : 'c' in n && inline(n.c),
    )
  const block = (b: Block): boolean =>
    b.t === 'p' ? inline(b.c) : b.t === 'pre' ? false : b.c.some(block)

  return blocks.some(block)
}

// plainText flattens a markdown tree, for notifications.
export function plainText(blocks: Block[], nameOf: (id: string) => string): string {
  const inline = (nodes: Inline[]): string =>
    nodes
      .map((n) => {
        if (n.t === 'br') return ' '

        if (n.t === 'mention') return mentionText(n.v, nameOf)

        if ('v' in n) return n.v

        return inline(n.c)
      })
      .join('')
  const block = (b: Block): string => {
    if (b.t === 'p') return inline(b.c)

    if (b.t === 'pre') return b.v

    return b.c.map(block).join(' ')
  }

  return blocks.map(block).join(' ').replace(/\s+/g, ' ').trim()
}
