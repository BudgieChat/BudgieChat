// The password rule. The server never sees a password, so only clients can hold it.
export const RULES: { label: string; ok: (password: string) => boolean }[] = [
  { label: '8 characters or more', ok: (p) => [...p].length >= 8 },
  { label: 'A lowercase letter', ok: (p) => /\p{Ll}/u.test(p) },
  { label: 'An uppercase letter', ok: (p) => /\p{Lu}/u.test(p) },
  { label: 'A digit', ok: (p) => /\p{N}/u.test(p) },
  { label: 'A symbol, like ! or #', ok: (p) => /[^\p{L}\p{N}]/u.test(p) },
]

export const passwordOk = (password: string) => RULES.every((r) => r.ok(password))
