// What a login form turns a password into, and the calls that take it.
import type { Api } from './api'
import type { E2e } from './e2e'
import type { Crypto } from './crypto'
import type { LoginResult } from './types'

// showCode shows a new recovery code and resolves once the user says they saved
// it. The request that makes the code real goes only after that.
export type ShowCode = (code: string) => Promise<void>

export class Auth {
  private api: Api
  private e2e: E2e
  private loadMe: () => Promise<void>
  constructor(api: Api, e2e: E2e, loadMe: () => Promise<void>) {
    this.api = api
    this.e2e = e2e
    this.loadMe = loadMe
  }

  private crypto(): Promise<Crypto> {
    return this.e2e.crypto()
  }

  // authKey asks the server for the account's salt and derives the key it checks.
  async authKey(email: string, password: string) {
    const pre = await this.api.prelogin(email)

    return (await this.crypto()).derive(password, pre.salt, pre.kdf)
  }

  // credentials is a new key pair and recovery code for a new password; the code shows first.
  private async credentials(password: string, show: ShowCode) {
    const c = await (await this.crypto()).credentials(password)

    await show(c.code)

    return c
  }

  // the keys of encrypted messages open with the same password. A failure there
  // does not undo the login: the app asks for the password again when it needs them.
  private async after(
    res: LoginResult,
    email: string,
    authKey: string,
    dmKey: Uint8Array,
  ): Promise<LoginResult> {
    if (res.token) this.api.token = res.token

    // /me names the workspace, which says where this account's keys are kept;
    // no usable /me, no login; the half session the server opened goes too
    try {
      await this.loadMe()
    } catch (e) {
      if (res.token) await this.api.logout().catch(() => {})

      this.api.token = null
      throw e
    }

    // the device's lists go by the email typed here, never by what the server says
    await this.e2e.setAccount(email)
    await this.e2e.rememberKeys(res.user.id, authKey, dmKey).catch(() => {})

    return res
  }

  async login(email: string, password: string): Promise<LoginResult> {
    const key = await this.authKey(email, password)

    return this.after(await this.api.login(email, key.authKey), email, key.authKey, key.dmKey)
  }

  async setup(
    b: {
      workspace_name: string
      email: string
      display_name: string
      nick: string
      setup_code: string
      password: string
    },
    show: ShowCode,
  ): Promise<LoginResult> {
    const { password, ...rest } = b
    const c = await this.credentials(password, show)

    return this.after(
      await this.api.setup({ ...rest, ...c.body }),
      b.email,
      c.body.auth_key,
      c.dmKey,
    )
  }

  async acceptInvite(
    token: string,
    b: { email: string; display_name: string; nick: string; password: string },
    show: ShowCode,
  ): Promise<LoginResult> {
    const { password, ...rest } = b
    const c = await this.credentials(password, show)
    const res = await this.api.acceptInvite(token, { ...rest, ...c.body })

    return this.after(res, b.email, c.body.auth_key, c.dmKey)
  }

  // resetPassword is a reset without the recovery code: a new key and a new code.
  // The web never asks for the code; the apps do. email
  // is only for this device's lists; the server does not take it.
  async resetPassword(
    token: string,
    email: string,
    password: string,
    show: ShowCode,
  ): Promise<LoginResult> {
    const c = await this.credentials(password, show)

    return this.after(await this.api.reset(token, c.body), email, c.body.auth_key, c.dmKey)
  }

  // changePassword seals my current key again with the new password. The key the
  // server gives must open with the old one to the key this device holds.
  async changePassword(email: string, oldPassword: string, newPassword: string) {
    const c = await this.crypto()
    const old = await this.authKey(email, oldPassword)
    const { key } = await this.api.myKeys(old.authKey)
    const secret = key?.locked ? c.unlock(key.locked, old.dmKey) : null
    const mine = secret && c.opened(secret)
    const pub = mine && c.publicOf(mine)
    const held = this.e2e.myKey()

    if (!mine || pub?.box !== key!.box || pub.sign !== key!.sign || (held && held.kid !== mine.kid))
      throw new Error('Your key on the server is not the one this device has. Log in again.')

    // only its salt and auth_key: the key stays the same
    const { body, dmKey } = await c.credentials(newPassword)

    await this.api.changePassword({
      old_auth_key: old.authKey,
      auth_key: body.auth_key,
      salt: body.salt,
      kid: mine.kid,
      locked: c.lock(mine, dmKey),
    })
  }

  // newRecoveryCode makes a new recovery code for my current key; the password
  // proves it is me. The old code stops opening it from the server.
  async newRecoveryCode(email: string, password: string, show: ShowCode) {
    const { authKey } = await this.authKey(email, password)
    const r = await this.e2e.newRecovery()
    // a wrong password or another key says so before a code is shown
    const { key } = await this.api.myKeys(authKey)

    if (!key || (await this.crypto()).keyId(key.box, key.sign) !== r.kid)
      throw new Error('Your key on the server is not the one this device has. Log in again.')

    await show(r.code)
    await this.api.setRecovery({
      auth_key: authKey,
      kid: r.kid,
      recovery_locked: r.recovery_locked,
    })
    this.e2e.recoverySaved()
  }
}
