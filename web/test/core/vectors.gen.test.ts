// Writes the e2e vectors the Swift and Kotlin tests read, from this core:
//   E2E_VECTORS=1 npx vitest run test/core/vectors.gen.test.ts
// Inputs that hold no keys (passwords, files, codes, rules) come from the
// current file; every key, envelope and sealed value is made again.
// "rules" are written by hand from the e2ee v2 spec, not by this core.
import { readFileSync, writeFileSync } from 'node:fs'
import sodium from 'libsodium-wrappers-sumo'
import { expect, it } from 'vitest'
import { makeCrypto, type MyKey, type Recipient, type Where } from '../../src/core/crypto'
import * as trust from '../../src/core/trust'
import type { Envelope } from '../../src/core/types'

// the copy the tests read; the apps keep their own
const HERE = new URL('./e2e-vectors.json', import.meta.url)
const APPLE = new URL(
  '../../../../apple/Packages/BudgieKit/Tests/BudgieCoreTests/Resources/e2e-vectors.json',
  import.meta.url,
)
const ANDROID = new URL(
  '../../../../android/app/src/test/resources/e2e-envelope-vectors.json',
  import.meta.url,
)

await sodium.ready
const c = makeCrypto(sodium as never)
const b64 = (b: Uint8Array) => sodium.to_base64(b, sodium.base64_variants.ORIGINAL)
const unb64 = (s: string) => sodium.from_base64(s, sodium.base64_variants.ORIGINAL)
const vectors = () => JSON.parse(readFileSync(HERE, 'utf8'))

type Named = { name: string; opener: string; where: Where; env: Envelope; fails: string }

// stage is the first step of opening that fails for opener: sig, open or none
function stage(v: ReturnType<typeof vectors>, n: Named) {
  if (!c.verify(n.env, n.where, v.keys.ada.pub.sign)) return 'sig'

  const mine = [c.fromStored(v.keys[n.opener].stored)]

  return c.open(n.env, mine, v.ids[n.opener]) === null ? 'open' : 'none'
}

it('kids, signed bytes and envelopes are what the vectors say', () => {
  const v = vectors()

  for (const k of v.kid) expect(c.keyId(k.box, k.sign)).toBe(k.kid)

  for (const s of v.signed) expect(c.signed(s.env, s.where)).toBe(s.signed)

  for (const e of v.envelope) {
    expect(c.signed(e.env, e.where), e.name).toBe(e.signed)
    expect(c.verify(e.env, e.where, v.keys.ada.pub.sign), e.name).toBe(true)

    for (const n of e.openers)
      expect(c.open(e.env, [c.fromStored(v.keys[n].stored)], v.ids[n]), e.name).toEqual(e.plain)

    expect(c.open(e.env, [c.fromStored(v.keys.dave.stored)], v.ids.dave), e.name).toBe(null)
  }

  for (const n of v.negatives) expect(stage(v, n), n.name).toBe(n.fails)
})

it('the recovery code reads and opens as the vectors say', () => {
  const v = vectors()

  for (const r of v.recovery.codes) {
    expect(c.recoveryCode(unb64(r.raw))).toBe(r.code)
    expect(b64(c.recoveryKey(unb64(r.raw)))).toBe(r.key)
  }

  for (const p of v.recovery.parse) {
    const raw = c.parseRecoveryCode(p.text)

    expect(raw && b64(raw), p.text).toBe(p.raw)
  }

  const open = c.unlock(v.recovery.locked, c.recoveryKey(unb64(v.recovery.codes[0].raw)))

  expect(open && b64(open.sign)).toBe(v.keys.ada.stored.sign)
})

it('the trust rules give what the vectors say', () => {
  const r = vectors().rules

  for (const x of r.seeKey) expect(trust.seeKey(x.pin, x.shown), x.name).toEqual(x.want)

  for (const x of r.approve) expect(trust.approve(x.pin, x.shown), x.name).toEqual(x.want)

  for (const x of r.verify)
    expect(trust.verify(x.pin, x.my_current, x.mine, x.theirs), x.name).toEqual(x.want)

  for (const x of r.signer)
    expect(trust.signer(x.kid, x.sender, x.me, x.my_keys, x.pin ?? undefined), x.name).toEqual(
      x.want,
    )

  for (const x of r.loginKey) expect(trust.loginKey(x.mine, x.shown, x.opened), x.name).toBe(x.want)

  for (const x of r.pickedMembers)
    expect(trust.pickedMembers(x.me, x.picked, x.server, x.stored), x.name).toEqual(x.want)

  for (const x of r.gate) expect(trust.gate(x.in), x.name).toBe(x.want)

  for (const x of r.editAllowed) expect(trust.editAllowed(x.original, x.now), x.name).toBe(x.want)
})

it.skipIf(!process.env.E2E_VECTORS)('writes e2e-vectors.json', async () => {
  const v = vectors()
  const out: Record<string, unknown> = {
    derive: v.derive,
    badKdf: v.badKdf,
    files: v.files,
    badFiles: v.badFiles,
    rules: v.rules,
  }

  const key = (): MyKey =>
    c.opened({ box: sodium.randombytes_buf(32), sign: sodium.crypto_sign_keypair().privateKey })
  const my: Record<string, MyKey> = { ada: key(), bob: key(), carol: key(), dave: key() }
  const ids = { ada: '1', bob: '2', carol: '10', dave: '9' }
  const pub = (n: string) => c.publicOf(my[n])

  out.ids = ids
  out.keys = Object.fromEntries(
    Object.keys(my).map((n) => [n, { stored: c.toStored(my[n]), pub: pub(n) }]),
  )
  out.kid = Object.keys(my).map((n) => ({ box: pub(n).box, sign: pub(n).sign, kid: pub(n).kid }))

  const { dmKey } = await c.derive(v.derive[0].password, v.derive[0].salt, v.derive[0].kdf)

  out.locked = c.lock(my.ada, dmKey)

  // --- the recovery code ---

  const raws = [sodium.randombytes_buf(16), new Uint8Array(16), new Uint8Array(16).fill(255)]
  const codes = raws.map((raw) => ({
    raw: b64(raw),
    code: c.recoveryCode(raw),
    key: b64(c.recoveryKey(raw)),
  }))
  const first = codes[0].code
  const parse = [
    first,
    first.toLowerCase(),
    first.replace(/-/g, ' '),
    first.replace(/-/g, ''),
    '0000-0000-0000-0000-0000-0000-00',
    'OOOO-oooo-0000-0000-0000-0000-00', // O and o read as 0
    'ZZZZ-ZZZZ-ZZZZ-ZZZZ-ZZZZ-ZZZZ-ZW', // the last 2 bits are zero
    'iiii-llll-1111-1111-1111-1111-10',
    'ZZZZ-ZZZZ-ZZZZ-ZZZZ-ZZZZ-ZZZZ-ZZ', // the last 2 bits are not zero
    first.slice(0, -1), // short
    first + '0', // long
    'UUUU-0000-0000-0000-0000-0000-00', // U is not in the alphabet
  ].map((text) => {
    const raw = c.parseRecoveryCode(text)

    return { text, raw: raw && b64(raw) }
  })

  out.recovery = { codes, parse, locked: c.lock(my.ada, c.recoveryKey(raws[0])) }

  // --- envelopes ---

  const to = (...names: string[]): Recipient[] =>
    names.map((n) => ({ user_id: ids[n as keyof typeof ids], kid: pub(n).kid, box: pub(n).box }))
  const root: Where = {
    channel_id: '9',
    parent_id: null,
    client_id: '0b8e6c1a-3f2d-4c5e-9a7b-1d2e3f4a5b6c',
    sender_id: '1',
  }
  const reply: Where = {
    channel_id: '9',
    parent_id: '1300',
    parent_sender: '10',
    parent_client: '7d1f0c2e-9b8a-4e5f-8c7d-6b5a4f3e2d1c',
    client_id: '5e4d3c2b-1a09-4f8e-9d7c-6b5a49382716',
    sender_id: '1',
  }
  const text = { body: 'Merhaba dünya ☕ 😀\n"tırnak" \\ / son', files: [] }
  const withFile = {
    body: 'a file',
    files: [
      {
        id: '77',
        key: b64(new Uint8Array(32)),
        header: b64(new Uint8Array(24)),
        name: 'ş.png',
        mime: 'image/png',
      },
    ],
  }
  const make = (name: string, where: Where, plain: unknown, recipients: string[]) => {
    const env = c.seal(plain, where, my.ada, to(...recipients))

    return { name, where, plain, env, signed: c.signed(env, where), openers: recipients }
  }

  out.envelope = [
    make('root to three', root, text, ['ada', 'bob', 'carol']),
    make('reply', reply, text, ['ada', 'bob', 'carol']),
    make('edit with a file', root, withFile, ['ada', 'bob']),
  ]

  // signed bytes on their own: copies go in by user id as a number
  out.signed = [
    {
      where: root,
      env: {
        kid: 'ab'.repeat(16),
        nonce: 'bm9uY2U=',
        ct: 'Y3Q/+w==',
        kc: 'a2M=',
        keys: [
          { user_id: '100', kid: 'c'.repeat(32), enc: 'MTAw' },
          { user_id: '9', kid: 'a'.repeat(32), enc: 'OQ==' },
          { user_id: '10', kid: 'b'.repeat(32), enc: 'MTA=' },
        ],
      },
    },
    {
      where: reply,
      env: { kid: 'ab'.repeat(16), nonce: 'bg==', ct: 'Yw==', kc: 'aw==', keys: [] },
    },
  ].map((s) => ({ ...s, signed: c.signed(s.env as never, s.where) }))

  // each fails at the step it names
  const base = c.seal(text, root, my.ada, to('ada', 'bob', 'carol'))
  const resign = (e: Omit<Envelope, 'sig'>): Envelope => ({
    ...e,
    sig: b64(sodium.crypto_sign_detached(c.signed(e, root), my.ada.sign)),
  })
  const bobCopy = base.keys.find((k) => k.user_id === ids.bob)!
  const flip = (s: string) => {
    const b = unb64(s)

    b[0] ^= 1

    return b64(b)
  }
  const neg = (name: string, opener: string, where: Where, env: Envelope, fails: string) => ({
    name,
    opener,
    where,
    env,
    fails,
  })

  out.negatives = [
    neg('as sealed', 'bob', root, base, 'none'),
    neg('ct changed', 'bob', root, { ...base, ct: flip(base.ct) }, 'sig'),
    neg('another channel', 'bob', { ...root, channel_id: '10' }, base, 'sig'),
    neg('another sender', 'bob', { ...root, sender_id: '2' }, base, 'sig'),
    neg('a copy dropped', 'bob', root, { ...base, keys: base.keys.slice(1) }, 'sig'),
    neg('copies reordered', 'bob', root, { ...base, keys: [...base.keys].reverse() }, 'none'),
    neg('kc changed, signed again', 'bob', root, resign({ ...base, kc: flip(base.kc) }), 'open'),
    neg(
      "bob's copy named carol's, signed again",
      'carol',
      root,
      resign({
        ...base,
        keys: base.keys.map((k) =>
          k.user_id === ids.carol ? { ...bobCopy, user_id: ids.carol, kid: k.kid } : k,
        ),
      }),
      'open',
    ),
  ]

  out.securityCode = [
    ['ada', 'bob'],
    ['bob', 'carol'],
    ['ada', 'dave'],
  ].map(([a, b]) => ({ a, b, code: c.securityCode(pub(a), pub(b)) }))

  writeFileSync(HERE, JSON.stringify(out))
  writeFileSync(APPLE, JSON.stringify(out))
  writeFileSync(ANDROID, JSON.stringify(out, null, 2) + '\n')
})
