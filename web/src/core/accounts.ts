// The accounts on this device, and the server urls they live on. One createClient per account.
import type { KeyValueStore } from './adapters'

export interface Account {
  server: string
  token: string | null // null after the session ended; the keys stay for the next login
  userId: string
  workspaceUid: string
  workspaceName: string
  email: string
  displayName: string
}

// A notification extension reads this entry too, in its own language: the format stays
// a JSON array of Account under this name.
export const ACCOUNTS_KEY = 'budgie.accounts'

export function accounts(secure: KeyValueStore) {
  const list = async (): Promise<Account[]> => {
    const raw = await secure.get(ACCOUNTS_KEY)

    try {
      const all = JSON.parse(raw ?? '[]')

      return Array.isArray(all) ? all : []
    } catch {
      // a broken entry: start again, so a login can be kept
      return []
    }
  }
  // changes run one after another: two at once would each write over the other
  let queue: Promise<unknown> = Promise.resolve()
  const change = (f: (all: Account[]) => Account[]) => {
    const run = queue.then(async () => secure.set(ACCOUNTS_KEY, JSON.stringify(f(await list()))))

    queue = run.catch(() => {})

    return run.then(() => {})
  }
  const same = (a: Account, b: Pick<Account, 'workspaceUid' | 'userId'>) =>
    a.workspaceUid === b.workspaceUid && a.userId === b.userId

  return {
    list,
    // the same person on the same workspace logging in again replaces the old entry
    add: (a: Account) => change((all) => [...all.filter((x) => !same(x, a)), a]),
    remove: (a: Pick<Account, 'workspaceUid' | 'userId'>) =>
      change((all) => all.filter((x) => !same(x, a))),
    // the session ended: the account stays, signed out
    signOut: (a: Pick<Account, 'workspaceUid' | 'userId'>) =>
      change((all) => all.map((x) => (same(x, a) ? { ...x, token: null } : x))),
    // whose push this is; undefined means show nothing
    async findByWorkspace(uid: string) {
      return (await list()).find((a) => a.workspaceUid === uid)
    },
  }
}

// normalizeServer turns what someone typed into a server url. http stays http, for a
// server on a LAN. Throws on what cannot be one.
export function normalizeServer(input: string): string {
  const s = input.trim().replace(/\/+$/, '')

  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(s) && !/^https?:\/\//i.test(s)) {
    throw new Error('This is not a server address.')
  }

  const m = /^(https?:\/\/)?([^\s/?#]+)(\/[^\s?#]*)?$/i.exec(s)

  if (!m || /[^\w.:\-[\]]/.test(m[2])) throw new Error('This is not a server address.')

  return (m[1]?.toLowerCase() ?? 'https://') + m[2] + (m[3] ?? '')
}

export const inviteLink = (server: string, token: string) =>
  `${server}/invite/${encodeURIComponent(token)}`
export const resetLink = (server: string, token: string) =>
  `${server}/reset/${encodeURIComponent(token)}`

// parseLink reads an invite or reset link someone opened.
export function parseLink(
  link: string,
): { server: string; kind: 'invite' | 'reset'; token: string } | null {
  const m = /^(https?:\/\/[^/?#]+(?:\/[^?#]*?)?)\/(invite|reset)\/([^/?#]+)\/?(?:[?#].*)?$/i.exec(
    link.trim(),
  )

  if (!m) return null

  try {
    return {
      server: m[1],
      kind: m[2].toLowerCase() as 'invite' | 'reset',
      token: decodeURIComponent(m[3]),
    }
  } catch {
    return null
  }
}

// checkServer says what is at a url: a server that needs setting up, one that does not,
// or an error to show when nothing there answers like a Budgie server.
export async function checkServer(
  fetchIt: (url: string) => Promise<{ ok: boolean; json(): Promise<unknown> }>,
  server: string,
): Promise<{ needsSetup: boolean }> {
  const res = await fetchIt(server + '/api/setup')
  const data = (res.ok ? await res.json().catch(() => null) : null) as { needed?: unknown } | null

  if (typeof data?.needed !== 'boolean')
    throw new Error('No Budgie server answers at this address.')

  return { needsSetup: data.needed }
}
