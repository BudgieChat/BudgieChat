// The trust rules of encrypted dms, as plain functions
// with no keys or io in them. The Swift and Kotlin cores have the same ones and
// run the same vectors (e2e-vectors.json, "rules").
//
// The one rule: nothing the server says is trusted. The device keeps three
// lists of its own (my keys, a pin per person, a member set per dm) and checks
// what the server shows against them.

export interface PubKey {
  kid: string
  box: string
  sign: string
}

// A pin is the keys this device trusted for one person, oldest first. The last
// is the current one. verified_kid is the key whose code the user compared.
export interface Pin {
  keys: PubKey[]
  verified_kid: string | null
}

export const current = (p: Pin): PubKey => p.keys[p.keys.length - 1]

export const isVerified = (p: Pin) => p.verified_kid !== null && p.verified_kid === current(p).kid

// firstSight pins the key the server shows now, only that one (TOFU).
export const firstSight = (shown: PubKey): Pin => ({ keys: [shown], verified_kid: null })

// seeKey is what happens when the server shows shown as someone's current key.
// changed: a "security code changed" line goes in the chat. pending: they are
// verified, so the pin stays and nothing is sent to them until the user approves.
export function seeKey(p: Pin, shown: PubKey): { pin: Pin; changed: boolean; pending: boolean } {
  if (shown.kid === current(p).kid) return { pin: p, changed: false, pending: false }

  if (isVerified(p)) return { pin: p, changed: true, pending: true }

  return { pin: append(p, shown), changed: true, pending: false }
}

// approve takes a pending key of a verified person; they are not verified any more.
export const approve = (p: Pin, shown: PubKey): Pin => ({ ...append(p, shown), verified_kid: null })

// a key seen before moves to the end, so it is current again
const append = (p: Pin, k: PubKey): Pin => ({
  ...p,
  keys: [...p.keys.filter((x) => x.kid !== k.kid), k],
})

// verify records a compared code. The code was made from mine and theirs; it
// counts only if both are still current, and then the pin keeps only theirs:
// a key slipped in before the comparison must not sign anything later.
export function verify(p: Pin, myCurrent: string, mine: string, theirs: string): Pin | null {
  if (mine !== myCurrent || theirs !== current(p).kid) return null

  return { keys: [current(p)], verified_kid: theirs }
}

// signer picks the key that checks a message's signature, from my lists only.
// null: the message is not shown ("could not be verified"). old: it shows with
// an "old key" mark.
export function signer(
  kid: string,
  senderId: string,
  myId: string,
  myKeys: PubKey[],
  pin: Pin | undefined,
): { key: PubKey; old: boolean } | null {
  const list = senderId === myId ? myKeys : (pin?.keys ?? [])
  const key = list.find((k) => k.kid === kid)

  if (!key) return null

  return { key, old: kid !== list[list.length - 1].kid }
}

// loginKey checks the key the server says is mine. opened: its locked opened
// with dm_key and its public keys match. add: a reset from another device, it
// joins my keys. alarm: writing stops; the server may roll me back to an old key.
export function loginKey(myKids: string[], shown: string, opened: boolean): 'ok' | 'add' | 'alarm' {
  if (!opened) return 'alarm'

  if (myKids[myKids.length - 1] === shown) return 'ok'

  return myKids.includes(shown) ? 'alarm' : 'add'
}

// sameSet: the same ids, each once. A list with an id twice never matches, so a
// server cannot hide a member behind a repeated one.
function sameSet(a: string[], b: string[]): boolean {
  const x = new Set(a)
  const y = new Set(b)

  return (
    x.size === a.length && y.size === b.length && x.size === y.size && a.every((id) => y.has(id))
  )
}

// pickedMembers is the member set of a dm the user starts by picking people:
// me and the picked ones, and the server's channel (and what this device keeps
// for it) must say the same. null: writing stays closed.
export function pickedMembers(
  me: string,
  picked: string[],
  server: string[],
  stored: string[] | null,
): string[] | null {
  const want = [...new Set([me, ...picked])]

  if (!sameSet(want, server) || (stored && !sameSet(want, stored))) return null

  return want
}

export type Block =
  | 'http' // DMs are encrypted end to end and do not work over http
  | 'no_key' // enter your password
  | 'key_alarm' // the login check of my key failed
  | 'members_changed' // the server shows other members than this device keeps
  | 'no_key_yet' // a recipient has not set up encryption
  | 'approve' // a verified recipient's key changed
  | 'alone' // everyone else is deactivated

export interface Recipient {
  id: string
  deactivated: boolean
  pin: Pin | null // null: no key
  pending: boolean // a new key waits for approval
}

// gate says why a dm may not be written now, null when it may. Run it again
// after every await and right before sending, and after a 409.
export function gate(g: {
  https: boolean
  haveKey: boolean
  keyAlarm: boolean
  stored: string[]
  server: string[]
  me: string
  members: Recipient[]
}): Block | null {
  if (!g.https) return 'http'

  if (!g.haveKey) return 'no_key'

  if (g.keyAlarm) return 'key_alarm'

  if (!sameSet(g.stored, g.server)) return 'members_changed'

  const others = g.members.filter((m) => m.id !== g.me)
  const active = others.filter((m) => !m.deactivated)

  if (active.some((m) => !m.pin)) return 'no_key_yet'

  if (active.some((m) => m.pending)) return 'approve'

  // a dm with only me is notes to self; one where everyone else is off goes to no one
  return others.length && !active.length ? 'alone' : null
}

// editAllowed: an edit goes only to the same people under the same keys as the
// message it changes, so its text and files reach no key that did not get them.
export function editAllowed(
  original: { user_id: string; kid: string }[],
  now: { user_id: string; kid: string }[],
): boolean {
  const key = (c: { user_id: string; kid: string }) => c.user_id + ':' + c.kid

  return sameSet(original.map(key), now.map(key))
}
