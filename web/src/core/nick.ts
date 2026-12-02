// Nick rules, the same as the server's checkNick (chat-backend internal/user/check.go).
// internal/user/testdata/nicks.json holds the cases both sides test against.

// normNick trims and lowers A-Z only, like the server.
export function normNick(n: string): string {
  return n.trim().replace(/[A-Z]/g, (c) => c.toLowerCase())
}

// RESERVED is the server's reservedNicks list.
export const RESERVED = new Set([
  'channel',
  'here',
  'everyone',
  'all',
  'team',
  'ai',
  'assistant',
  'bot',
  'system',
  'help',
  'info',
  'budgie',
  'admin',
  'administrator',
  'owner',
  'mod',
  'moderator',
  'staff',
  'support',
  'security',
  'official',
  'unknown',
  'deleted',
  'noreply',
  'me',
  'you',
])

// nickProblem is the first rule a normNick'd value breaks, '' when it is fine.
export function nickProblem(n: string): string {
  if (n.length < 2 || n.length > 15) return 'Use 2 to 15 characters.'

  if (/[^a-z0-9._]/.test(n)) return 'Use only a-z, 0-9, dots and underscores.'

  if (/^[._]/.test(n)) return 'Start with a letter or a number.'

  if (n.endsWith('.')) return "A username can't end with a dot."

  if (n.includes('..')) return "Don't use two dots in a row."

  if (RESERVED.has(n)) return 'This username is reserved. Pick another one.'

  return ''
}

export const isValidNick = (n: string) => nickProblem(n) === ''

export const NICK_TAKEN = 'This username is taken. Try another one.'

const TR: Record<string, string> = { ç: 'c', ğ: 'g', ı: 'i', ö: 'o', ş: 's', ü: 'u' }

// suggestNick makes a nick from a name for the sign-up forms: Turkish letters to
// ASCII, spaces to dots, everything else that breaks the rules dropped, 15 at most.
export function suggestNick(name: string): string {
  const s = name
    .replace(/İ/g, 'i')
    .toLowerCase()
    .replace(/[çğıöşü]/g, (c) => TR[c])
    .replace(/\s+/g, '.')
    .replace(/[^a-z0-9._]/g, '')
    .replace(/\.{2,}/g, '.')
    .replace(/^[._]+/, '')

  return s.slice(0, 15).replace(/\.+$/, '')
}
