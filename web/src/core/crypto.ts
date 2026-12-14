// Everything that touches keys. It takes libsodium as an argument, so it costs nothing until
// a password is typed (the web's libsodium is about 190 KB gzip).
//
// A password never leaves the device. argon2id turns it into a master key;
// keyed blake2b of the master gives auth_key, which the server checks, and
// dm_key, which seals the user's secret keys and never leaves the device.
// chat-backend/internal/user/cred.go has the same steps in Go.
import type { Sodium } from './adapters'
import { cmpId } from './list'
import type { Envelope, Kdf, NewKey } from './types'

export type { Envelope, Kdf, NewKey }

export interface SecretKeys {
  box: Uint8Array // the 32 byte seed of an X-Wing key (ML-KEM-768 + X25519)
  sign: Uint8Array // Ed25519, 64 bytes
}

// MyKey is one of my key pairs, opened.
export interface MyKey extends SecretKeys {
  kid: string
}

// A member to seal a message key for: the box key I pinned for them.
export interface Recipient {
  user_id: string
  kid: string
  box: string
}

// Where binds a message to its place: a server moving it, or putting it in
// someone else's name, breaks the signature.
// A reply also names its root by who wrote it and its client_id: the root's server
// id alone lets a server show another message as that root.
export interface Where {
  channel_id: string
  parent_id: string | null
  parent_sender?: string
  parent_client?: string
  client_id: string
  sender_id: string
}

// The kdf of new passwords, the server's v1. Prelogin may not ask for less:
// a server that could would guess the password from auth_key cheaply. Nor for
// much more, which would hang the device.
export const KDF: Kdf = { alg: 'argon2id13', ops: 3, mem: 64 << 20 }
// 256 MiB is about what a phone browser gives a page before it is killed
const MAX = { ops: 10, mem: 256 << 20 }

export type Crypto = ReturnType<typeof makeCrypto>

export function makeCrypto(sodium: Sodium) {
  const LOCK_AD = 'budgie key v1'
  const ascii = (s: string) => Uint8Array.from(s, (ch) => ch.charCodeAt(0))

  const b64 = (b: Uint8Array) => sodium.to_base64(b, sodium.base64_variants.ORIGINAL)
  const unb64 = (s: string) => sodium.from_base64(s, sodium.base64_variants.ORIGINAL)

  // derive turns a password into auth_key (base64) and dm_key.
  async function derive(password: string, salt: string, kdf: Kdf) {
    if (
      kdf.alg !== KDF.alg ||
      !Number.isInteger(kdf.ops) ||
      !Number.isInteger(kdf.mem) ||
      kdf.ops < KDF.ops ||
      kdf.mem < KDF.mem ||
      kdf.ops > MAX.ops ||
      kdf.mem > MAX.mem
    ) {
      throw new Error('The server asked for a password hash this app does not accept.')
    }

    // ponytail: on the main thread where the platform has no async one, about a second
    const master = await (sodium.crypto_pwhash_async ?? sodium.crypto_pwhash)(
      32,
      password.normalize('NFC'),
      unb64(salt),
      kdf.ops,
      kdf.mem,
      sodium.crypto_pwhash_ALG_ARGON2ID13,
    )
    const authKey = sodium.crypto_generichash(32, 'budgie auth', master)
    const dmKey = sodium.crypto_generichash(32, 'budgie dm', master)

    sodium.memzero(master)

    return { authKey: b64(authKey), dmKey }
  }

  // credentials is what setup, an invite and a reset without the code send for
  // a new password (body): auth_key, a fresh salt and a new key pair sealed with
  // the new dm_key and with a new recovery code. dmKey stays on the device;
  // code is shown once, the user writes it down.
  async function credentials(password: string) {
    const salt = b64(sodium.randombytes_buf(16))
    const { authKey, dmKey } = await derive(password, salt, KDF)
    const seed = sodium.randombytes_buf(32)
    const sign = sodium.crypto_sign_keypair()
    const secret = { box: seed, sign: sign.privateKey }
    const raw = sodium.randombytes_buf(16)
    const key: NewKey = {
      box: b64(sodium.crypto_kem_xwing_seed_keypair(seed).publicKey),
      sign: b64(sign.publicKey),
      locked: lock(secret, dmKey),
      recovery_locked: lock(secret, recoveryKey(raw)),
    }
    const code = recoveryCode(raw)

    sodium.memzero(seed)
    sodium.memzero(raw)

    return { body: { auth_key: authKey, salt, key }, dmKey, code }
  }

  // --- the recovery code ---

  // 16 random bytes as 26 characters of Crockford base32 (the last 2 bits zero),
  // in groups of 4. chat-backend/internal/user/cred.go writes the same.
  const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'

  function recoveryCode(raw: Uint8Array): string {
    let out = ''
    let acc = 0
    let bits = 0

    for (const b of raw) {
      acc = ((acc << 8) | b) & 0xffff
      bits += 8

      while (bits >= 5) {
        bits -= 5
        out += CROCKFORD[(acc >> bits) & 31]
      }
    }

    out += CROCKFORD[(acc << (5 - bits)) & 31]

    return out.match(/.{1,4}/g)!.join('-')
  }

  // parseRecoveryCode reads what the user typed: any case, O as 0, I and L as 1,
  // dashes and spaces dropped. null when it is not 26 characters of the alphabet
  // or the last 2 bits are not zero.
  function parseRecoveryCode(text: string): Uint8Array | null {
    const s = text.toUpperCase().replace(/[\s-]/g, '').replace(/O/g, '0').replace(/[IL]/g, '1')

    if (s.length !== 26) return null

    const raw: number[] = []
    let acc = 0
    let bits = 0

    for (const ch of s) {
      const v = CROCKFORD.indexOf(ch)

      if (v < 0) return null

      acc = ((acc << 5) | v) & 0xffff
      bits += 5

      if (bits >= 8) {
        bits -= 8
        raw.push((acc >> bits) & 255)
      }
    }

    return (acc & ((1 << bits) - 1)) === 0 ? new Uint8Array(raw) : null
  }

  // recoveryKey seals the secret keys like dm_key does. The code is random, so no argon2.
  const recoveryKey = (raw: Uint8Array) => sodium.crypto_generichash(32, 'budgie recovery v1', raw)

  // keyId is the kid of a key pair: 16 bytes of blake2b over a label and both
  // public keys, lower case hex. The server and every client get the same one,
  // and one kid is always one key.
  function keyId(box: string, sign: string): string {
    const h = sodium.crypto_generichash(
      16,
      new Uint8Array([...ascii('budgie kid v6'), ...unb64(box), ...unb64(sign)]),
      null,
    )

    return Array.from(h, (b) => b.toString(16).padStart(2, '0')).join('')
  }

  // lock seals both secret keys with dm_key: a nonce, then XChaCha20-Poly1305 of both.
  function lock(s: SecretKeys, dmKey: Uint8Array): string {
    const nonce = sodium.randombytes_buf(sodium.crypto_aead_xchacha20poly1305_ietf_NPUBBYTES)
    const plain = new Uint8Array([...s.box, ...s.sign])
    const sealed = sodium.crypto_aead_xchacha20poly1305_ietf_encrypt(
      plain,
      LOCK_AD,
      null,
      nonce,
      dmKey,
    )

    sodium.memzero(plain)

    return b64(new Uint8Array([...nonce, ...sealed]))
  }

  // unlock opens what lock sealed; null when dm_key is not the one that sealed it.
  function unlock(locked: string, dmKey: Uint8Array): SecretKeys | null {
    const b = unb64(locked)
    const n = sodium.crypto_aead_xchacha20poly1305_ietf_NPUBBYTES

    try {
      const plain = sodium.crypto_aead_xchacha20poly1305_ietf_decrypt(
        null,
        b.slice(n),
        LOCK_AD,
        b.slice(0, n),
        dmKey,
      )

      return { box: plain.slice(0, 32), sign: plain.slice(32) }
    } catch {
      return null
    }
  }

  // --- encrypted direct messages (v6) ---

  // Every message has its own random key K. K opens ct; kc commits to K, so a
  // sender cannot give two members two texts for one ct. K is sealed to each
  // recipient's box key, one copy each, and the sender signs it all.
  const MSG_AD = 'budgie msg v6'
  const NONCE = 24
  const XWING_CT = 1120
  const wrapAD = (userId: string, kid: string) => `budgie wrap v6|${userId}|${kid}`
  const keyCommit = (K: Uint8Array) => b64(sodium.crypto_generichash(32, 'budgie key commit v6', K))

  // signed is the bytes the signature covers: a json array of strings, no spaces.
  // The copies go in by user id as a number ("user_id:kid:enc"). w comes from
  // what the client knows, not from the server.
  function signed(e: Omit<Envelope, 'v' | 'sig'>, w: Where): string {
    const copies = [...e.keys]
      .sort((a, b) => cmpId(a.user_id, b.user_id))
      .map((k) => `${k.user_id}:${k.kid}:${k.enc}`)

    return JSON.stringify([
      'budgie-dm-v6',
      w.channel_id,
      w.parent_id ?? '',
      w.parent_sender ?? '',
      w.parent_client ?? '',
      w.client_id,
      w.sender_id,
      e.kid,
      e.nonce,
      e.ct,
      e.kc,
      ...copies,
    ])
  }

  // An X-Wing ciphertext, then a nonce and K sealed with the shared secret.
  // The ad names the copy's owner and key: it opens for no one else.
  function wrap(key: Uint8Array, to: Recipient): string {
    const { ciphertext, sharedSecret } = sodium.crypto_kem_xwing_enc(unb64(to.box))
    const nonce = sodium.randombytes_buf(NONCE)
    const sealed = sodium.crypto_aead_xchacha20poly1305_ietf_encrypt(
      key,
      wrapAD(to.user_id, to.kid),
      null,
      nonce,
      sharedSecret,
    )

    sodium.memzero(sharedSecret)

    return b64(new Uint8Array([...ciphertext, ...nonce, ...sealed]))
  }

  // unwrap throws when the copy is not for this key
  function unwrap(enc: string, my: MyKey, myId: string): Uint8Array {
    const b = unb64(enc)
    const ss = sodium.crypto_kem_xwing_dec(b.slice(0, XWING_CT), my.box)

    try {
      return sodium.crypto_aead_xchacha20poly1305_ietf_decrypt(
        null,
        b.slice(XWING_CT + NONCE),
        wrapAD(myId, my.kid),
        b.slice(XWING_CT, XWING_CT + NONCE),
        ss,
      )
    } finally {
      sodium.memzero(ss)
    }
  }

  // seal encrypts plain ({ body, files }) under a new K, seals K to every
  // recipient (me among them, from my own key) and signs it all.
  function seal(plain: unknown, w: Where, me: MyKey, to: Recipient[]): Envelope {
    const K = sodium.randombytes_buf(32)
    const nonce = sodium.randombytes_buf(NONCE)
    const ct = sodium.crypto_aead_xchacha20poly1305_ietf_encrypt(
      JSON.stringify(plain),
      MSG_AD,
      null,
      nonce,
      K,
    )
    const e = {
      kid: me.kid,
      nonce: b64(nonce),
      ct: b64(ct),
      kc: keyCommit(K),
      keys: to.map((r) => ({ user_id: r.user_id, kid: r.kid, enc: wrap(K, r) })),
    }

    sodium.memzero(K)

    return { v: 6, ...e, sig: b64(sodium.crypto_sign_detached(signed(e, w), me.sign)) }
  }

  // verify checks the signature for w with the sender's sign key
  function verify(e: Envelope, w: Where, senderSign: string): boolean {
    try {
      return sodium.crypto_sign_verify_detached(unb64(e.sig), signed(e, w), unb64(senderSign))
    } catch {
      return false
    }
  }

  // open finds my copy, checks kc and decrypts; null when nothing opens. mine is
  // every key this device holds: an old message may be sealed to an old one.
  function open(e: Envelope, mine: MyKey[], myId: string): unknown {
    for (const k of e.keys ?? []) {
      const my = k.user_id === myId && mine.find((m) => m.kid === k.kid)

      if (!my) continue

      try {
        const K = unwrap(k.enc, my, myId)

        if (K.length !== 32 || keyCommit(K) !== e.kc) continue

        const plain = sodium.crypto_aead_xchacha20poly1305_ietf_decrypt(
          null,
          unb64(e.ct),
          MSG_AD,
          unb64(e.nonce),
          K,
        )

        sodium.memzero(K)

        return JSON.parse(sodium.to_string(plain))
      } catch {
        // the next copy
      }
    }

    return null
  }

  const CHUNK = 64 << 10

  // sealFile encrypts a file in 64 KB pieces (secretstream), so a piece cannot be
  // cut, moved or dropped unnoticed. key and header travel inside the message.
  // ponytail: the whole file is in memory twice; stream it if big files hurt
  function sealFile(data: Uint8Array) {
    const key = sodium.crypto_secretstream_xchacha20poly1305_keygen()
    const { state, header } = sodium.crypto_secretstream_xchacha20poly1305_init_push(key)
    const parts: Uint8Array[] = []

    for (let i = 0; i < data.length || i === 0; i += CHUNK) {
      const last = i + CHUNK >= data.length
      const tag = last
        ? sodium.crypto_secretstream_xchacha20poly1305_TAG_FINAL
        : sodium.crypto_secretstream_xchacha20poly1305_TAG_MESSAGE

      parts.push(
        sodium.crypto_secretstream_xchacha20poly1305_push(
          state,
          data.subarray(i, i + CHUNK),
          null,
          tag,
        ),
      )

      if (last) break
    }

    return { data: concat(parts), key: b64(key), header: b64(header) }
  }

  // openFile decrypts what sealFile made; null when anything was changed or cut.
  function openFile(data: Uint8Array, key: string, header: string): Uint8Array | null {
    try {
      const state = sodium.crypto_secretstream_xchacha20poly1305_init_pull(
        unb64(header),
        unb64(key),
      )
      const size = CHUNK + sodium.crypto_secretstream_xchacha20poly1305_ABYTES
      const parts: Uint8Array[] = []

      for (let i = 0; i < data.length; i += size) {
        const r = sodium.crypto_secretstream_xchacha20poly1305_pull(
          state,
          data.subarray(i, i + size),
          null,
        )

        if (!r) return null

        parts.push(r.message)
        const final = r.tag === sodium.crypto_secretstream_xchacha20poly1305_TAG_FINAL

        if (final !== i + size >= data.length) return null // a final piece in the middle, or none at the end
      }

      return parts.length ? concat(parts) : null
    } catch {
      return null
    }
  }

  function concat(parts: Uint8Array[]): Uint8Array {
    const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0))
    let at = 0

    for (const p of parts) {
      out.set(p, at)
      at += p.length
    }

    return out
  }

  // securityCode is the same 60 digits on both sides for two people's keys, in
  // 12 groups. Read aloud or compared side by side, it shows that nobody in
  // between swapped a key.
  function securityCode(
    a: { box: string; sign: string },
    b: { box: string; sign: string },
  ): string[] {
    const [x, y] = [a.box + a.sign, b.box + b.sign].sort()
    const h = sodium.crypto_generichash(64, x + '|' + y, null)
    const groups: string[] = []

    for (let i = 0; i < 12; i++) {
      const n = h.slice(i * 5, i * 5 + 5).reduce((v, byte) => v * 256 + byte, 0)

      groups.push(String(n % 100000).padStart(5, '0'))
    }

    return groups
  }

  // keys as they sit in local storage, base64
  const toStored = (k: MyKey) => ({ kid: k.kid, box: b64(k.box), sign: b64(k.sign) })
  const fromStored = (k: { kid: string; box: string; sign: string }): MyKey => ({
    kid: k.kid,
    box: unb64(k.box),
    sign: unb64(k.sign),
  })
  const publicOf = (k: MyKey) => ({
    kid: k.kid,
    box: b64(sodium.crypto_kem_xwing_seed_keypair(k.box).publicKey),
    sign: b64(k.sign.slice(32)),
  })

  // opened makes MyKey from secret keys a lock gave, with the kid of their public keys
  function opened(s: SecretKeys): MyKey {
    const box = b64(sodium.crypto_kem_xwing_seed_keypair(s.box).publicKey)

    return { ...s, kid: keyId(box, b64(s.sign.slice(32))) }
  }

  return {
    derive,
    credentials,
    lock,
    unlock,
    recoveryCode,
    parseRecoveryCode,
    recoveryKey,
    keyId,
    signed,
    wrap,
    unwrap,
    seal,
    verify,
    open,
    keyCommit,
    sealFile,
    openFile,
    securityCode,
    toStored,
    fromStored,
    publicOf,
    opened,
  }
}
