// What a login form turns a password into, and the calls that take it.
import type { Api } from './api'
import type { E2e } from './e2e'
import type { Crypto } from './crypto'
import type { LoginResult } from './types'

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

  // credentials is what setup, an invite and a reset send for a new password.
  async credentials(password: string) {
    return (await this.crypto()).credentials(password)
  }

  // the keys of encrypted messages open with the same password. A failure there
  // does not undo the login: the app asks for the password again when it needs them.
  private async after(res: LoginResult, authKey: string, dmKey: Uint8Array): Promise<LoginResult> {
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

    await this.e2e.rememberKeys(res.user.id, authKey, dmKey).catch(() => {})

    return res
  }

  async login(email: string, password: string): Promise<LoginResult> {
    const key = await this.authKey(email, password)

    return this.after(await this.api.login(email, key.authKey), key.authKey, key.dmKey)
  }

  async setup(b: {
    workspace_name: string
    email: string
    display_name: string
    nick: string
    setup_code: string
    password: string
  }): Promise<LoginResult> {
    const { password, ...rest } = b
    const c = await this.credentials(password)

    return this.after(await this.api.setup({ ...rest, ...c.body }), c.body.auth_key, c.dmKey)
  }

  async acceptInvite(
    token: string,
    b: { email: string; display_name: string; nick: string; password: string },
  ): Promise<LoginResult> {
    const { password, ...rest } = b
    const c = await this.credentials(password)
    const res = await this.api.acceptInvite(token, { ...rest, ...c.body })

    return this.after(res, c.body.auth_key, c.dmKey)
  }

  async resetPassword(token: string, password: string): Promise<LoginResult> {
    const c = await this.credentials(password)

    return this.after(await this.api.reset(token, c.body), c.body.auth_key, c.dmKey)
  }

  // changePassword opens the user's keys with the old password and seals them
  // again with the new one; a key the old password cannot open stays behind.
  async changePassword(email: string, oldPassword: string, newPassword: string) {
    const c = await this.crypto()
    const old = await this.authKey(email, oldPassword)
    const { keys } = await this.api.myKeys(old.authKey)
    const { body: fresh, dmKey } = await c.credentials(newPassword)
    const locked: Record<string, string> = {}

    for (const k of keys) {
      const secret = k.locked ? c.unlock(k.locked, old.dmKey) : null
      // only to the public keys the server lists with it, as rememberKeys takes them
      const pub = secret && c.publicOf({ kid: k.kid, ...secret })

      if (secret && pub?.box === k.box && pub.sign === k.sign) locked[k.kid] = c.lock(secret, dmKey)
    }

    await this.api.changePassword({
      old_auth_key: old.authKey,
      auth_key: fresh.auth_key,
      salt: fresh.salt,
      locked,
    })
  }
}
