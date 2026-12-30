<script lang="ts">
  import AuthLayout from '../components/AuthLayout.svelte'
  import Problem from '../components/Problem.svelte'
  import { api, errorText } from '../lib/api'
  import { client } from '../lib/client.svelte'

  // setup is offered only while the server has no workspace
  let setupNeeded = $state(false)
  api<{ needed: boolean }>('GET', '/setup')
    .then((r) => (setupNeeded = r.needed))
    .catch(() => {})

  let email = $state('')
  // the email typed here last, never the one the server shows
  client.e2e
    .savedEmail()
    .then((e) => (email ||= e))
    .catch(() => {})
  let password = $state('')
  let error = $state('')
  let busy = $state(false)
  // a deleted account lands here
  const deleted = location.search === '?deleted'

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      // the keys of encrypted messages open with the same password, before the page reloads
      await client.auth.login(email, password)
      location.assign('/') // a fresh start loads everything for the new session
    } catch (err) {
      error = errorText(err)
      busy = false
    }
  }
</script>

<AuthLayout title="Log in">
  <form class="flex flex-col gap-[18px]" onsubmit={submit}>
    {#if deleted}<Problem
        text="Your account is closed. The server deletes your messages and files now; you can close this page."
        done
      />{/if}
    <div class="flex flex-col gap-1.5">
      <label for="email" class="text-[13px] font-semibold">Email</label>
      <input
        id="email"
        class="input"
        type="email"
        autocomplete="email"
        required
        bind:value={email}
      />
    </div>
    <div class="flex flex-col gap-1.5">
      <label for="password" class="text-[13px] font-semibold">Password</label>
      <input
        id="password"
        aria-invalid={!!error}
        class={['input', error && 'border-error']}
        type="password"
        autocomplete="current-password"
        required
        bind:value={password}
      />
    </div>
    {#if error}<Problem text={error} />{/if}
    <button class="btn btn-primary h-11 text-sm" disabled={busy}
      >{busy ? 'Logging in…' : 'Log in'}</button
    >
    <p class="text-[13px] leading-normal text-ink-2">
      Forgot your password? An admin of this workspace can send you a reset link.
    </p>
  </form>
  {#snippet footer()}
    {#if setupNeeded}New server? <a class="link" href="/setup">Set up the workspace</a>{/if}
  {/snippet}
</AuthLayout>
