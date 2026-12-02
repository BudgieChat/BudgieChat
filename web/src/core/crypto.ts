// Everything that touches keys. It takes libsodium as an argument, so it costs nothing until
// a password is typed (the web's libsodium is about 190 KB gzip).
//
// A password never leaves the device. argon2id turns it into a master key;
// keyed blake2b of the master gives auth_key, which the server checks, and
// dm_key, which seals the user's secret keys and never leaves the device.
// chat-backend/internal/user/cred.go has the same steps in Go.
import type { Sodium } from './adapters'
import type { Envelope, Kdf, NewKey } from './types'

export type { Envelope, Kdf, NewKey }

export interface SecretKeys {
  box: Uint8Array // X25519
  sign: Uint8Array // Ed25519, 64 bytes
}

// MyKey is one of my key pairs, opened.
export interface MyKey extends SecretKeys {
  kid: string
}

// A member to seal a message for: their newest box key.
export interface Recipient {
  user_id: string
  kid: string
  box: string
}

// Where binds a message to its place: a server moving it, or putting it in
// someone else's name, breaks the signature.
export interface Where {
  channel_id: string
  parent_id: string | null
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

  // credentials is what setup, an invite and a reset send for a new password
  // (body): auth_key, a fresh salt and a new key pair sealed with the new dm_key.
  // dmKey stays on the device; it opens the keys once the server gave them a kid.
  async function credentials(password: string) {
    const salt = b64(sodium.randombytes_buf(16))
    const { authKey, dmKey } = await derive(password, salt, KDF)
    const box = sodium.crypto_box_keypair()
    const sign = sodium.crypto_sign_keypair()
    const key: NewKey = {
      box: b64(box.publicKey),
      sign: b64(sign.publicKey),
      locked: lock({ box: box.privateKey, sign: sign.privateKey }, dmKey),
    }

    return { body: { auth_key: authKey, salt, key }, dmKey }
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

  // --- encrypted direct messages ---

  const MSG_AD = 'budgie dm v1'

  // The signature covers a hash of the message key too. XChaCha20-Poly1305 does
  // not commit to its key, so without it a sender could make one ct that opens
  // to a different text for each member under a different key.
  function signed(e: Pick<Envelope, 'kid' | 'nonce' | 'ct'>, w: Where, key: Uint8Array): string {
    return JSON.stringify([
      'budgie-dm-v2',
      w.channel_id,
      w.parent_id ?? '',
      w.client_id,
      w.sender_id,
      e.kid,
      e.nonce,
      e.ct,
      b64(sodium.crypto_generichash(32, key, 'budgie dm key')),
    ])
  }

  // seal encrypts plain under a new message key, seals that key to every
  // recipient (me too) and signs it all.
  function seal(plain: unknown, w: Where, me: MyKey, to: Recipient[]): Envelope {
    const key = sodium.crypto_aead_xchacha20poly1305_ietf_keygen()
    const nonce = sodium.randombytes_buf(sodium.crypto_aead_xchacha20poly1305_ietf_NPUBBYTES)
    const ct = sodium.crypto_aead_xchacha20poly1305_ietf_encrypt(
      JSON.stringify(plain),
      MSG_AD,
      null,
      nonce,
      key,
    )
    const e = {
      v: 1 as const,
      kid: me.kid,
      nonce: b64(nonce),
      ct: b64(ct),
      keys: to.map((r) => ({
        user_id: r.user_id,
        kid: r.kid,
        enc: b64(sodium.crypto_box_seal(key, unb64(r.box))),
      })),
    }
    const sig = b64(sodium.crypto_sign_detached(signed(e, w, key), me.sign))

    sodium.memzero(key)

    return { ...e, sig }
  }

  // keyOf finds the message key in a copy sealed to one of my keys, checks it
  // against the signature, and decrypts. A key given back may have copies from
  // several members; junk from one is skipped.
  function keyOf(
    e: Envelope,
    w: Where,
    senderSign: string,
    mine: MyKey[],
    myId: string,
  ): { key: Uint8Array; plain: Uint8Array } | null {
    for (const k of e.keys) {
      const my = k.user_id === myId && mine.find((m) => m.kid === k.kid)

      if (!my) continue

      try {
        const key = sodium.crypto_box_seal_open(
          unb64(k.enc),
          sodium.crypto_scalarmult_base(my.box),
          my.box,
        )

        if (!sodium.crypto_sign_verify_detached(unb64(e.sig), signed(e, w, key), unb64(senderSign)))
          continue

        const plain = sodium.crypto_aead_xchacha20poly1305_ietf_decrypt(
          null,
          unb64(e.ct),
          MSG_AD,
          unb64(e.nonce),
          key,
        )

        return { key, plain }
      } catch {
        // the next copy
      }
    }

    return null
  }

  // open checks the signature with the sender's sign key, then decrypts with
  // whichever of my keys the message was sealed to. null when either fails.
  function open(e: Envelope, w: Where, senderSign: string, mine: MyKey[], myId: string): unknown {
    const got = keyOf(e, w, senderSign, mine, myId)

    if (!got) return null

    try {
      return JSON.parse(sodium.to_string(got.plain))
    } catch {
      return null
    }
  }

  // reseal gives toBox the key of a message that checks out for w, as open
  // does. w comes from the caller, not the server: a server that slips in a
  // message of another conversation gets nothing.
  function reseal(
    e: Envelope,
    w: Where,
    senderSign: string,
    mine: MyKey[],
    myId: string,
    toBox: string,
  ): string | null {
    const got = keyOf(e, w, senderSign, mine, myId)

    return got && b64(sodium.crypto_box_seal(got.key, unb64(toBox)))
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

  // Pins are sealed with a key only my box key gives: anyone can seal to my
  // public key, so a sealed box would let the server write pins for me.
  function pinsKey(me: MyKey): Uint8Array {
    return sodium.crypto_generichash(32, 'budgie pins', me.box)
  }

  function sealPins(pins: unknown, me: MyKey): string {
    const nonce = sodium.randombytes_buf(sodium.crypto_aead_xchacha20poly1305_ietf_NPUBBYTES)
    const ct = sodium.crypto_aead_xchacha20poly1305_ietf_encrypt(
      JSON.stringify(pins),
      'budgie pins v1',
      null,
      nonce,
      pinsKey(me),
    )

    return b64(new Uint8Array([...nonce, ...ct]))
  }

  function openPins(sealed: string, me: MyKey): unknown {
    const b = unb64(sealed)
    const n = sodium.crypto_aead_xchacha20poly1305_ietf_NPUBBYTES

    try {
      const plain = sodium.crypto_aead_xchacha20poly1305_ietf_decrypt(
        null,
        b.slice(n),
        'budgie pins v1',
        b.slice(0, n),
        pinsKey(me),
      )

      return JSON.parse(sodium.to_string(plain))
    } catch {
      return null
    }
  }

  // restoreCode is what someone who lost their keys reads to the person who
  // gives them back: 20 digits (66 bits) from their new public keys. Fewer digits
  // would let a server find another key with the same code by trying.
  function restoreCode(k: { box: string; sign: string }): string[] {
    const h = sodium.crypto_generichash(32, 'budgie restore|' + k.box + k.sign, null)
    const n = h.slice(0, 9).reduce((v, byte) => v * 256n + BigInt(byte), 0n) % 10n ** 20n

    return n.toString().padStart(20, '0').match(/\d{5}/g)!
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
    box: b64(sodium.crypto_scalarmult_base(k.box)),
    sign: b64(k.sign.slice(32)),
  })

  return {
    derive,
    credentials,
    lock,
    unlock,
    seal,
    open,
    reseal,
    sealFile,
    openFile,
    securityCode,
    sealPins,
    openPins,
    restoreCode,
    toStored,
    fromStored,
    publicOf,
  }
}
