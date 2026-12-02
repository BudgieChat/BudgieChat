// The pages of the app and the paths that open them.

export type Route =
  | {
      name:
        | 'home'
        | 'login'
        | 'setup'
        | 'browse'
        | 'newdm'
        | 'search'
        | 'reminders'
        | 'profile'
        | 'admin'
        | 'call'
    }
  | { name: 'notfound' }
  | { name: 'invite' | 'reset'; token: string }
  | { name: 'channel'; id: string; rootId?: string }
  | { name: 'settings'; id: string }

const routes: [RegExp, (m: string[]) => Route][] = [
  [/^\/$/, () => ({ name: 'home' })],
  [/^\/login$/, () => ({ name: 'login' })],
  [/^\/setup$/, () => ({ name: 'setup' })],
  [/^\/invite\/([^/]+)$/, (m) => ({ name: 'invite', token: decodeURIComponent(m[1]) })],
  [/^\/reset\/([^/]+)$/, (m) => ({ name: 'reset', token: decodeURIComponent(m[1]) })],
  [/^\/c\/(\d+)$/, (m) => ({ name: 'channel', id: m[1] })],
  [/^\/c\/(\d+)\/t\/(\d+)$/, (m) => ({ name: 'channel', id: m[1], rootId: m[2] })],
  [/^\/c\/(\d+)\/settings$/, (m) => ({ name: 'settings', id: m[1] })],
  [/^\/browse$/, () => ({ name: 'browse' })],
  [/^\/dm\/new$/, () => ({ name: 'newdm' })],
  [/^\/search$/, () => ({ name: 'search' })],
  [/^\/reminders$/, () => ({ name: 'reminders' })],
  [/^\/profile$/, () => ({ name: 'profile' })],
  [/^\/admin$/, () => ({ name: 'admin' })],
  [/^\/call$/, () => ({ name: 'call' })],
]

export function matchRoute(path: string): Route {
  for (const [re, make] of routes) {
    const m = path.match(re)
    if (!m) continue
    // a cut link has a broken %-escape
    try {
      return make(m)
    } catch {
      return { name: 'notfound' }
    }
  }
  return { name: 'notfound' }
}

export function channelPath(channelId: string, rootId?: string | null): string {
  return rootId ? `/c/${channelId}/t/${rootId}` : `/c/${channelId}`
}
