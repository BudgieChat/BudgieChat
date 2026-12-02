import { readFileSync } from 'node:fs'
import sodium from 'libsodium-wrappers-sumo'
import { expect, it } from 'vitest'
import { KDF, makeCrypto } from '../../src/core/crypto'

await sodium.ready
const {
  credentials,
  derive,
  lock,
  open,
  openFile,
  openPins,
  publicOf,
  reseal,
  restoreCode,
  seal,
  sealFile,
  sealPins,
  securityCode,
  unlock,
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
    sodium.to_base64(sodium.crypto_scalarmult_base(secret.box), sodium.base64_variants.ORIGINAL),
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

  expect(b64(sodium.crypto_scalarmult_base(secret.box))).toBe(go.key.box)
  expect(b64(secret.sign.slice(32))).toBe(go.key.sign)
})

it('seals a message for every member and opens it only as signed', async () => {
  await sodium.ready

  const key = (kid: string) => {
    const box = sodium.crypto_box_keypair()
    const sign = sodium.crypto_sign_keypair()

    return { kid, box: box.privateKey, sign: sign.privateKey }
  }
  const ada = key('1')
  const bob = key('2')
  const eve = key('3')
  const to = [ada, bob].map((k, i) => ({
    user_id: String(i + 1),
    kid: k.kid,
    box: publicOf(k).box,
  }))
  const where = { channel_id: '9', parent_id: null, client_id: 'c1', sender_id: '1' }
  const e = seal({ body: 'hi ☕' }, where, ada, to)
  const adaSign = publicOf(ada).sign

  expect(open(e, where, adaSign, [bob], '2')).toEqual({ body: 'hi ☕' })
  expect(open(e, where, adaSign, [ada], '1')).toEqual({ body: 'hi ☕' })
  // not a member; a moved message; another sender's name; a swapped text
  expect(open(e, where, adaSign, [eve], '3')).toBeNull()
  expect(open(e, { ...where, channel_id: '10' }, adaSign, [bob], '2')).toBeNull()
  expect(open(e, { ...where, sender_id: '3' }, adaSign, [bob], '2')).toBeNull()
  expect(
    open({ ...e, ct: seal({ body: 'evil' }, where, ada, to).ct }, where, adaSign, [bob], '2'),
  ).toBeNull()
  expect(open(e, where, publicOf(eve).sign, [bob], '2')).toBeNull()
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

it('gives both sides the same security code', async () => {
  await sodium.ready
  const a = publicOf({
    kid: '1',
    box: sodium.crypto_box_keypair().privateKey,
    sign: sodium.crypto_sign_keypair().privateKey,
  })
  const b = publicOf({
    kid: '2',
    box: sodium.crypto_box_keypair().privateKey,
    sign: sodium.crypto_sign_keypair().privateKey,
  })
  const code = securityCode(a, b)

  expect(code).toEqual(securityCode(b, a))
  expect(code).toHaveLength(12)
  expect(code.every((g) => /^\d{5}$/.test(g))).toBe(true)
  const me = {
    kid: '1',
    box: sodium.crypto_box_keypair().privateKey,
    sign: sodium.crypto_sign_keypair().privateKey,
  }

  expect(openPins(sealPins({ '2': b }, me), me)).toEqual({ '2': b })
  expect(
    openPins(sealPins({}, me), { ...me, box: sodium.crypto_box_keypair().privateKey }),
  ).toBeNull()
})

it('seals a message key again for a new key, and gives a stable code', async () => {
  const key = (kid: string) => ({
    kid,
    box: sodium.crypto_box_keypair().privateKey,
    sign: sodium.crypto_sign_keypair().privateKey,
  })
  const ada = key('1')
  const bob = key('2')
  const adaNew = key('3')
  const where = { channel_id: '9', parent_id: null, client_id: 'c1', sender_id: '1' }
  const to = [
    { user_id: '1', kid: ada.kid, box: publicOf(ada).box },
    { user_id: '2', kid: bob.kid, box: publicOf(bob).box },
  ]
  const e = seal({ body: 'old' }, where, ada, to)
  const adaSign = publicOf(ada).sign
  // bob gives ada's new key the message key; ada opens the message with it
  const enc = reseal(e, where, adaSign, [bob], '2', publicOf(adaNew).box)!
  const restored = { ...e, keys: [...e.keys, { user_id: '1', kid: adaNew.kid, enc }] }

  expect(open(restored, where, adaSign, [adaNew], '1')).toEqual({ body: 'old' })
  // not for a message of another conversation, whatever the server says
  expect(
    reseal(e, { ...where, channel_id: '10' }, adaSign, [bob], '2', publicOf(adaNew).box),
  ).toBeNull()
  expect(reseal(e, where, adaSign, [adaNew], '2', publicOf(adaNew).box)).toBeNull() // not bob's to open

  const code = restoreCode(publicOf(adaNew))

  expect(code).toEqual(restoreCode(publicOf(adaNew)))
  expect(code.join('')).toMatch(/^\d{20}$/)
  expect(code).not.toEqual(restoreCode(publicOf(ada)))
})

it('gives a restore code that changes in every group from key to key', () => {
  const rand = () => sodium.to_base64(sodium.randombytes_buf(32), sodium.base64_variants.ORIGINAL)
  const codes = Array.from({ length: 300 }, () => restoreCode({ box: rand(), sign: rand() }))

  expect(codes.every((c) => c.length === 4 && /^\d{20}$/.test(c.join('')))).toBe(true)
  expect(new Set(codes.map((c) => c.join(''))).size).toBe(300)

  // the first group is as random as the last, not a fixed prefix
  for (let g = 0; g < 4; g++) expect(new Set(codes.map((c) => c[g])).size).toBeGreaterThan(250)
})

it('does not open a copy that holds another key than the signed one', async () => {
  // one ct, two keys: the signature binds the one the sender sealed with
  const ada = {
    kid: '1',
    box: sodium.crypto_box_keypair().privateKey,
    sign: sodium.crypto_sign_keypair().privateKey,
  }
  const bob = {
    kid: '2',
    box: sodium.crypto_box_keypair().privateKey,
    sign: sodium.crypto_sign_keypair().privateKey,
  }
  const where = { channel_id: '9', parent_id: null, client_id: 'c1', sender_id: '1' }
  const e = seal({ body: 'x' }, where, ada, [{ user_id: '2', kid: '2', box: publicOf(bob).box }])
  const other = sodium.crypto_aead_xchacha20poly1305_ietf_keygen()
  const swapped = {
    ...e,
    keys: [
      {
        user_id: '2',
        kid: '2',
        enc: sodium.to_base64(
          sodium.crypto_box_seal(other, sodium.crypto_scalarmult_base(bob.box)),
          sodium.base64_variants.ORIGINAL,
        ),
      },
    ],
  }

  expect(open(swapped, where, publicOf(ada).sign, [bob], '2')).toBeNull()
})

// --- what the signature and the pins bind ---

const newKey = (kid: string) => ({
  kid,
  box: sodium.crypto_box_keypair().privateKey,
  sign: sodium.crypto_sign_keypair().privateKey,
})
const b64 = (b: Uint8Array) => sodium.to_base64(b, sodium.base64_variants.ORIGINAL)

it.each([
  ['another dm', { channel_id: '10' }],
  ['into a thread', { parent_id: '70' }],
  ['under another client_id', { client_id: 'c2' }],
  ["in someone else's name", { sender_id: '3' }],
])('does not open a message the server moved %s', (_, moved) => {
  const ada = newKey('1')
  const bob = newKey('2')
  const where = { channel_id: '9', parent_id: null, client_id: 'c1', sender_id: '1' }
  const e = seal({ body: 'yes, approved' }, where, ada, [
    { user_id: '2', kid: bob.kid, box: publicOf(bob).box },
  ])
  const adaSign = publicOf(ada).sign

  expect(open(e, where, adaSign, [bob], '2')).toEqual({ body: 'yes, approved' })
  expect(open(e, { ...where, ...moved }, adaSign, [bob], '2')).toBeNull()
  expect(reseal(e, { ...where, ...moved }, adaSign, [bob], '2', publicOf(ada).box)).toBeNull()
})

it('does not open a reply the server moved out of its thread', () => {
  const ada = newKey('1')
  const bob = newKey('2')
  const where = { channel_id: '9', parent_id: '70', client_id: 'c1', sender_id: '1' }
  const e = seal({ body: 'no' }, where, ada, [
    { user_id: '2', kid: bob.kid, box: publicOf(bob).box },
  ])
  const adaSign = publicOf(ada).sign

  expect(open(e, where, adaSign, [bob], '2')).toEqual({ body: 'no' })
  expect(open(e, { ...where, parent_id: null }, adaSign, [bob], '2')).toBeNull()
  expect(open(e, { ...where, parent_id: '71' }, adaSign, [bob], '2')).toBeNull()
})

it('opens only the copy addressed to me, not one for another user sealed to my key', () => {
  const ada = newKey('1')
  const bob = newKey('2')
  const where = { channel_id: '9', parent_id: null, client_id: 'c1', sender_id: '1' }
  // the copy says user 3, but bob's key opens it
  const e = seal({ body: 'for carol' }, where, ada, [
    { user_id: '3', kid: bob.kid, box: publicOf(bob).box },
  ])
  const adaSign = publicOf(ada).sign

  expect(open(e, where, adaSign, [bob], '3')).toEqual({ body: 'for carol' })
  expect(open(e, where, adaSign, [bob], '2')).toBeNull()
})

it('refuses a signature that does not commit to the message key', () => {
  // the envelope as seal makes it, signed over everything but the hash of the key
  const ada = newKey('1')
  const bob = newKey('2')
  const where = { channel_id: '9', parent_id: null, client_id: 'c1', sender_id: '1' }
  const key = sodium.crypto_aead_xchacha20poly1305_ietf_keygen()
  const nonce = sodium.randombytes_buf(sodium.crypto_aead_xchacha20poly1305_ietf_NPUBBYTES)
  const ct = sodium.crypto_aead_xchacha20poly1305_ietf_encrypt(
    JSON.stringify({ body: 'two faces' }),
    'budgie dm v1',
    null,
    nonce,
    key,
  )
  const e = {
    v: 1 as const,
    kid: ada.kid,
    nonce: b64(nonce),
    ct: b64(ct),
    keys: [
      {
        user_id: '2',
        kid: bob.kid,
        enc: b64(sodium.crypto_box_seal(key, sodium.crypto_scalarmult_base(bob.box))),
      },
    ],
  }
  const sign = (commit: string) =>
    b64(
      sodium.crypto_sign_detached(
        JSON.stringify([
          'budgie-dm-v2',
          where.channel_id,
          '',
          where.client_id,
          where.sender_id,
          e.kid,
          e.nonce,
          e.ct,
          commit,
        ]),
        ada.sign,
      ),
    )
  const adaSign = publicOf(ada).sign
  const commit = b64(sodium.crypto_generichash(32, key, 'budgie dm key'))

  // the same envelope with the key in the signature opens: the test builds it right
  expect(open({ ...e, sig: sign(commit) }, where, adaSign, [bob], '2')).toEqual({
    body: 'two faces',
  })
  expect(open({ ...e, sig: sign('') }, where, adaSign, [bob], '2')).toBeNull()
})

it('does not open pins sealed by someone who knows only my public key', () => {
  const me = newKey('1')
  const mine = sealPins({ '2': { kid: '5' } }, me)

  expect(openPins(mine, me)).toEqual({ '2': { kid: '5' } })

  // the server knows my public box key and how pins are sealed
  const guess = sodium.crypto_generichash(32, 'budgie pins', sodium.crypto_scalarmult_base(me.box))
  const nonce = sodium.randombytes_buf(sodium.crypto_aead_xchacha20poly1305_ietf_NPUBBYTES)
  const ct = sodium.crypto_aead_xchacha20poly1305_ietf_encrypt(
    JSON.stringify({ '2': { kid: '666' } }),
    'budgie pins v1',
    null,
    nonce,
    guess,
  )

  expect(openPins(b64(new Uint8Array([...nonce, ...ct])), me)).toBeNull()
  // nor with another key of mine
  expect(openPins(mine, newKey('2'))).toBeNull()
})
