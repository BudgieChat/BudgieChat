<script lang="ts">
  import { ApiError, errorText, type Footprint, type User } from '../lib/api'
  import { client } from '../lib/client.svelte'
  import { formatSize } from '@budgiechat/core'
  import Problem from './Problem.svelte'

  // Two steps: my password, then what goes and the red button. user is who an admin
  // deletes; without it the account is my own. The server checks all of it again.
  let { user, oncancel, ondone }: { user?: User; oncancel?: () => void; ondone: () => void } =
    $props()

  const id = $derived('delete-' + (user?.id ?? 'me'))
  let password = $state('')
  let email = $state('')
  let proof = $state('') // the auth_key of the password that was right
  let found = $state<Footprint>()
  let busy = $state(false)
  let error = $state('')

  async function run(action: () => Promise<void>) {
    busy = true
    error = ''
    try {
      await action()
    } catch (e) {
      error =
        e instanceof ApiError && e.code === 'wrong_password'
          ? 'The password is wrong.'
          : errorText(e)
    }
    busy = false
  }

  function verify(e: SubmitEvent) {
    e.preventDefault()
    run(async () => {
      const { authKey } = await client.auth.authKey(client.e2e.email(), password)
      found = await client.api.verify(authKey, user?.id)
      proof = authKey
      password = ''
    })
  }

  function remove(e: SubmitEvent) {
    e.preventDefault()
    run(async () => {
      if (user) await client.api.deleteUser(user.id, proof, email)
      else await client.deleteAccount(proof)
      ondone()
    })
  }

  function cancel() {
    found = undefined
    proof = password = email = error = ''
    oncancel?.()
  }

  const count = (n: number, one: string) => `${n.toLocaleString('en')} ${one}${n === 1 ? '' : 's'}`
</script>

{#if !found}
  <form class="flex max-w-[420px] flex-col gap-3.5" onsubmit={verify}>
    <div class="flex flex-col gap-1.5">
      <label for="{id}-password" class="text-[13px] font-semibold">Your password</label>
      <input
        id="{id}-password"
        class="input"
        type="password"
        autocomplete="current-password"
        required
        bind:value={password}
      />
    </div>
    <div class="flex flex-wrap gap-2">
      <button class="btn btn-danger h-11 px-5" disabled={busy}
        >{busy ? 'Checking…' : 'Continue'}</button
      >
      {#if oncancel}<button type="button" class="btn h-11 px-5" onclick={cancel}>Cancel</button
        >{/if}
    </div>
    {#if error}<Problem text={error} />{/if}
  </form>
{:else if found.only_admin}
  <div class="flex flex-col items-start gap-3.5">
    <Problem
      text="You are the only admin, so your account cannot be deleted yet. Invite another admin first."
    />
    <button class="btn" onclick={cancel}>Back</button>
  </div>
{:else}
  <form class="flex max-w-[520px] flex-col gap-3.5" onsubmit={remove}>
    <p class="text-sm">
      This deletes {user ? `${user.display_name}'s` : 'your'} account with
      <strong
        >{count(found.messages, 'message')} and {count(found.files, 'file')}{found.bytes
          ? ` (${formatSize(found.bytes)})`
          : ''}</strong
      >. {user ? 'They are' : 'You are'} logged out everywhere right away. The messages and files go in
      the background; you do not have to wait. Nobody can undo this.
    </p>
    {#if user && found.webhooks}
      <p class="text-sm">
        They made {count(found.webhooks, 'webhook')}. The URLs keep working, and they may know them:
        give those webhooks a new URL below.
      </p>
    {/if}
    {#if user}
      <div class="flex flex-col gap-1.5">
        <label for="{id}-email" class="text-[13px] font-semibold"
          >Type {user.email} to confirm</label
        >
        <input
          id="{id}-email"
          class="input"
          autocomplete="off"
          autocapitalize="none"
          spellcheck="false"
          required
          bind:value={email}
        />
      </div>
    {/if}
    <div class="flex flex-wrap gap-2">
      <button type="button" class="btn h-11 px-5" onclick={cancel}>Cancel</button>
      <button
        class="btn h-11 border-error-text bg-error-text px-5 font-bold text-white hover:bg-[#a82313]"
        disabled={busy || (!!user && email.trim().toLowerCase() !== user.email.toLowerCase())}
        >{busy ? 'Deleting…' : user ? 'Delete account' : 'Delete my account'}</button
      >
    </div>
    {#if error}<Problem text={error} />{/if}
  </form>
{/if}
