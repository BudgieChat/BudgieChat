// The emoji of the reaction pop-up. The list loads with its first opening.
import type { IconName } from '../components/Icon.svelte'

export interface Emoji {
  unicode: string
  label: string
  words: string[] // lower case words of its name and tags
}

export interface EmojiGroup {
  name: string
  icon: IconName
  list: Emoji[]
}

export const GROUPS: [string, IconName, number[]][] = [
  ['People', 'smile', [0, 1]],
  ['Nature', 'tree', [3]],
  ['Food', 'food', [4]],
  ['Travel', 'airplane', [5]],
  ['Activities', 'trophy', [6]],
  ['Objects', 'bulb', [7]],
  ['Symbols', 'hash', [8]],
  ['Flags', 'flag', [9]],
]

let loading: Promise<EmojiGroup[]> | undefined

// ponytail: no skin tones and no check for what this system can draw; add them when someone asks
export function loadEmoji(): Promise<EmojiGroup[]> {
  loading ??= import('emojibase-data/en/compact.json').then(({ default: data }) => {
    const sorted = data.filter((e) => e.order !== undefined).sort((a, b) => a.order! - b.order!)
    return GROUPS.map(([name, icon, ids]) => ({
      name,
      icon,
      list: sorted
        .filter((e) => ids.includes(e.group!))
        .map((e) => ({
          unicode: e.unicode,
          label: e.label,
          words: `${e.label} ${(e.tags ?? []).join(' ')}`.toLowerCase().split(/[^\p{L}\p{N}]+/u),
        })),
    }))
  })
  return loading
}

// searchEmoji finds every word of the query at the start of a word of the emoji,
// the ones with it in their name first.
export function searchEmoji(groups: EmojiGroup[], query: string, max = 120): Emoji[] {
  const terms = query.toLowerCase().split(/\s+/).filter(Boolean)
  if (!terms.length) return []
  const named: Emoji[] = []
  const tagged: Emoji[] = []
  for (const g of groups) {
    for (const e of g.list) {
      if (!terms.every((t) => e.words.some((w) => w.startsWith(t)))) continue
      const inName = e.label.toLowerCase().split(/[^\p{L}\p{N}]+/u)
      ;(terms.every((t) => inName.some((w) => w.startsWith(t))) ? named : tagged).push(e)
    }
  }
  return [...named, ...tagged].slice(0, max)
}

// Apple's picker, ⌃⌘Space, types into the search: one emoji there is the answer.
export function isOneEmoji(s: string): boolean {
  const t = s.trim()
  if (!t || new TextEncoder().encode(t).length > 64) return false
  if ([...new Intl.Segmenter().segment(t)].length !== 1) return false
  return /\p{Extended_Pictographic}|\p{Regional_Indicator}|⃣/u.test(t)
}

const RECENT_KEY = 'budgie.emoji'
const RECENT_MAX = 8
const STARTERS = ['👍', '❤️', '😂', '🎉', '👀', '✅', '🙏', '🚀']

function readRecent(): string[] {
  try {
    return JSON.parse(localStorage.getItem(RECENT_KEY) ?? '[]')
  } catch {
    return []
  }
}

// what this browser used last, then the usual ones
export function recentEmoji(): string[] {
  return [...new Set([...readRecent(), ...STARTERS])].slice(0, RECENT_MAX)
}

export function rememberEmoji(emoji: string) {
  try {
    const list = [emoji, ...readRecent().filter((e) => e !== emoji)].slice(0, RECENT_MAX)
    localStorage.setItem(RECENT_KEY, JSON.stringify(list))
  } catch {
    // private mode: the list starts over next time
  }
}

export type Spot = [group: number, index: number]

// moveSpot is where an arrow key goes in rows of cols emoji, over groups of these sizes.
export function moveSpot(sizes: number[], at: Spot | null, key: string, cols: number): Spot | null {
  const first = sizes.findIndex((n) => n > 0)
  if (first < 0) return null
  if (!at) return [first, 0]
  const [g, i] = at
  const prevGroup = () => sizes.slice(0, g).findLastIndex((n) => n > 0)
  const nextGroup = () => {
    const j = sizes.slice(g + 1).findIndex((n) => n > 0)
    return j < 0 ? -1 : g + 1 + j
  }
  if (key === 'ArrowRight') {
    if (i + 1 < sizes[g]) return [g, i + 1]
    const n = nextGroup()
    return n < 0 ? at : [n, 0]
  }
  if (key === 'ArrowLeft') {
    if (i > 0) return [g, i - 1]
    const p = prevGroup()
    return p < 0 ? at : [p, sizes[p] - 1]
  }
  const col = i % cols
  if (key === 'ArrowDown') {
    if (i + cols < sizes[g]) return [g, i + cols]
    // a short last row: its last emoji, when there is a row below this one
    if (Math.floor(i / cols) < Math.floor((sizes[g] - 1) / cols)) return [g, sizes[g] - 1]
    const n = nextGroup()
    return n < 0 ? at : [n, Math.min(col, sizes[n] - 1)]
  }
  if (key === 'ArrowUp') {
    if (i - cols >= 0) return [g, i - cols]
    const p = prevGroup()
    if (p < 0) return at
    const lastRow = Math.floor((sizes[p] - 1) / cols) * cols
    return [p, Math.min(lastRow + col, sizes[p] - 1)]
  }
  return at
}
