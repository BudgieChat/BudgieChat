import { readFileSync } from 'node:fs'
import sodium from 'libsodium-wrappers-sumo'
import { expect, it } from 'vitest'
import { KDF, makeCrypto, type MyKey, type Where } from '../../src/core/crypto'

await sodium.ready
const {
  credentials,
  derive,
  keyId,
  lock,
  open,
  openFile,
  opened,
  parseRecoveryCode,
  publicOf,
  recoveryKey,
  seal,
  sealFile,
  securityCode,
  unlock,
  verify,
} = makeCrypto(sodium as never)

// the server's Go reads the same files (internal/user/cred_test.go)
const testdata = (name: string) =>
  JSON.parse(
    readFileSync(new URL(`../../../internal/user/testdata/${name}`, import.meta.url), 'utf8'),
  )
const vector = testdata('authkey.json')

it('derives the auth key the server expects', async () => {
  const { authKey, dmKey } = await derive(vector.password, vector.salt, KDF)

  expect(authKey).toBe(vector.auth_key)
  expect(sodium.to_base64(dmKey, sodium.base64_variants.ORIGINAL)).not.toBe(authKey)
})

it('refuses a kdf weaker or much heavier than v1', async () => {
  for (const kdf of [
    { ...KDF, ops: 2 },
    { ...KDF, mem: 32 << 20 },
    { ...KDF, alg: 'argon2i13' },
    { ...KDF, mem: 2 ** 31 },
    { ...KDF, mem: 512 << 20 },
    { ...KDF, ops: 3.5 },
    { ...KDF, ops: 11 },
    { ...KDF, mem: (64 << 20) + 0.5 },
  ]) {
    await expect(derive('pw', vector.salt, kdf)).rejects.toThrow()
  }
})

it('takes a password the same however its letters were typed', async () => {
  const composed = 'çiçek'.normalize('NFC')
  const decomposed = 'çiçek'.normalize('NFD')

  expect(decomposed).not.toBe(composed)
  const a = await derive(composed, vector.salt, KDF)
  const b = await derive(decomposed, vector.salt, KDF)

  expect(b.authKey).toBe(a.authKey)
  expect(b.dmKey).toEqual(a.dmKey)
})

it('seals the secret keys so only the same password opens them', async () => {
  const { body: c } = await credentials('correct horse ☕')

  expect(sodium.from_base64(c.salt, sodium.base64_variants.ORIGINAL)).toHaveLength(16)
  expect(sodium.from_base64(c.key.locked, sodium.base64_variants.ORIGINAL)).toHaveLength(136)
  const { authKey, dmKey } = await derive('correct horse ☕', c.salt, KDF)

  expect(authKey).toBe(c.auth_key)
  const secret = unlock(c.key.locked, dmKey)!

  // the opened box key is the one whose public key the server keeps
  expect(
    sodium.to_base64(
      sodium.crypto_kem_xwing_seed_keypair(secret.box).publicKey,
      sodium.base64_variants.ORIGINAL,
    ),
  ).toBe(c.key.box)
  expect(unlock(c.key.locked, (await derive('wrong', c.salt, KDF)).dmKey)).toBeNull()
  // sealed again with another key, the old one no longer opens it
  const other = sodium.randombytes_buf(32)
  const again = lock(secret, other)

  expect(unlock(again, other)?.sign).toEqual(secret.sign)
  expect(unlock(again, dmKey)).toBeNull()
})

it('opens keys the server binary sealed for install.sh', async () => {
  const go = testdata('credentials.json')
  const { authKey, dmKey } = await derive(go.password, go.salt, KDF)

  expect(authKey).toBe(go.auth_key)
  const secret = unlock(go.key.locked, dmKey)!
  const b64 = (b: Uint8Array) => sodium.to_base64(b, sodium.base64_variants.ORIGINAL)

  expect(b64(sodium.crypto_kem_xwing_seed_keypair(secret.box).publicKey)).toBe(go.key.box)
  expect(b64(secret.sign.slice(32))).toBe(go.key.sign)
  // the same kid, and the recovery code the Go binary showed opens the same key
  expect(keyId(go.key.box, go.key.sign)).toBe(go.kid)
  const raw = parseRecoveryCode(go.recovery_code)!
  const viaCode = unlock(go.key.recovery_locked, recoveryKey(raw))!

  expect(b64(viaCode.sign)).toBe(b64(secret.sign))
})

it('encrypts files in pieces that cannot be cut', async () => {
  await sodium.ready

  for (const size of [0, 5, 64 << 10, (64 << 10) + 1, 200_000]) {
    const data = sodium.randombytes_buf(size)
    const f = sealFile(data)

    expect(openFile(f.data, f.key, f.header)).toEqual(data)
  }

  const f = sealFile(sodium.randombytes_buf(200_000))
  const piece = (64 << 10) + sodium.crypto_secretstream_xchacha20poly1305_ABYTES

  expect(openFile(f.data.slice(0, piece), f.key, f.header)).toBeNull() // cut short
  const changed = f.data.slice()

  changed[10] ^= 1
  expect(openFile(changed, f.key, f.header)).toBeNull()
})

it('gives both sides the same security code', () => {
  const a = publicOf(newKey())
  const b = publicOf(newKey())
  const code = securityCode(a, b)

  expect(code).toEqual(securityCode(b, a))
  expect(code).toHaveLength(12)
  expect(code.every((g) => /^\d{5}$/.test(g))).toBe(true)
  expect(securityCode(a, publicOf(newKey()))).not.toEqual(code)
})

it('makes a recovery code that opens what it sealed, typed any way', async () => {
  const c = await credentials('pw')
  const raw = parseRecoveryCode(c.code.toLowerCase().replace(/-/g, ' ').replace(/0/g, 'o'))!
  const secret = unlock(c.body.key.recovery_locked, recoveryKey(raw))!

  expect(publicOf(opened(secret)).sign).toBe(c.body.key.sign)
  expect(parseRecoveryCode(c.code + 'A')).toBeNull()
})

// a key pair as a device holds it, with its kid
function newKey(): MyKey {
  return opened({ box: sodium.randombytes_buf(32), sign: sodium.crypto_sign_keypair().privateKey })
}

const pub = (k: MyKey) => publicOf(k)
const to = (id: string, k: MyKey) => ({ user_id: id, kid: k.kid, box: pub(k).box })
const where: Where = {
  channel_id: '9',
  parent_id: null,
  client_id: '0b8f8c2e-4b8e-4f0e-9b1e-0c2a6a7d1e11',
  sender_id: '1',
}

it('seals a message to each member, and each opens it with their own key', () => {
  const ada = newKey()
  const bob = newKey()
  const e = seal({ body: 'hi' }, where, ada, [to('1', ada), to('2', bob)])

  expect(e.v).toBe(6)
  expect(e.kid).toBe(ada.kid)
  expect(verify(e, where, pub(ada).sign)).toBe(true)
  expect(open(e, [ada], '1')).toEqual({ body: 'hi' })
  expect(open(e, [bob], '2')).toEqual({ body: 'hi' })
  // an old key of bob's opens nothing sealed to the new one, nor bob's copy in ada's name
  expect(open(e, [newKey()], '2')).toBeNull()
  expect(open(e, [bob], '1')).toBeNull()
})

it('signs the place: a moved message or another sender does not check', () => {
  const ada = newKey()
  const e = seal({ body: 'hi' }, where, ada, [to('1', ada)])

  for (const w of [
    { ...where, channel_id: '10' },
    { ...where, sender_id: '2' },
    { ...where, client_id: '0b8f8c2e-4b8e-4f0e-9b1e-0c2a6a7d1e12' },
    { ...where, parent_id: '5', parent_sender: '1', parent_client: where.client_id },
  ])
    expect(verify(e, w, pub(ada).sign)).toBe(false)

  expect(verify(e, where, pub(newKey()).sign)).toBe(false)
  // a copy taken out or swapped breaks it too
  expect(verify({ ...e, keys: [] }, where, pub(ada).sign)).toBe(false)
})

it('opens nothing whose key commitment does not hold', () => {
  const ada = newKey()
  const e = seal({ body: 'hi' }, where, ada, [to('1', ada)])
  const other = seal({ body: 'other' }, where, ada, [to('1', ada)])

  expect(open({ ...e, kc: other.kc }, [ada], '1')).toBeNull()
  expect(open({ ...e, ct: other.ct }, [ada], '1')).toBeNull()
})

it('works out the same kid for the same public keys, and another for any other', () => {
  const k = newKey()
  const p = pub(k)

  expect(keyId(p.box, p.sign)).toBe(k.kid)
  expect(k.kid).toMatch(/^[0-9a-f]{32}$/)
  expect(keyId(pub(newKey()).box, p.sign)).not.toBe(k.kid)
  // the lock keeps the same key under a new dm_key
  const dm = sodium.randombytes_buf(32)

  expect(opened(unlock(lock(k, dm), dm)!).kid).toBe(k.kid)
})
