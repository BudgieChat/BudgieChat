// The one client of this tab. Core keeps the state; the components read it through s().
import { createClient, type AppState, type Device } from '@budgiechat/core'
import { platform } from './platform.svelte'

// The web client logs in with a cookie, so it sends no token.
export const DEVICE: Device = { platform: 'web', name: 'Web browser' }

export const client = createClient({
  server: '', // the page's own origin
  token: null,
  device: DEVICE,
  platform,
  // encrypted dms need https or localhost: over plain http any script could read the keys
  secure: isSecureContext,
  // the session ended somewhere else (logout, deactivate, password reset)
  onSessionEnded: (reason) => {
    if (reason !== 'logout') location.assign('/login')
  },
  // a hello for someone else: another tab logged in with another account
  onAccountMismatch: () => location.reload(),
})

// the network came back or the tab shows again: connect now, not at the end of the backoff
addEventListener('online', () => client.socket.wake())
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) client.socket.wake()
})

// the store is replaced on every change, never changed in place
let snap = $state.raw<AppState>(client.get())
client.subscribe((next) => (snap = next))

export const s = () => snap

// SESSION is whose session this browser has. Tabs share one cookie: when one logs in
// as someone else, the others start over instead of going on in one name with the
// other's session.
const SESSION = 'budgie.session'
let sessionOf: string | undefined
client.subscribe((next) => {
  const id = next.me?.id
  if (!id || id === sessionOf) return
  sessionOf = id
  try {
    localStorage.setItem(SESSION, id)
  } catch {
    // no storage: the socket's hello still catches it
  }
})

export function watchSession() {
  addEventListener('storage', (e) => {
    if (e.key === SESSION && e.newValue && snap.me && e.newValue !== snap.me.id) location.reload()
  })
}
