<script lang="ts">
  import { ApiError, errorText, type DataExport } from '../lib/api'
  import { client } from '../lib/client.svelte'
  import { formatSize, formatTime } from '@budgiechat/core'
  import Icon from './Icon.svelte'
  import Problem from './Problem.svelte'

  // A zip of my own data, made in the background.
  let now = $state<DataExport>()
  let password = $state('')
  let busy = $state(false)
  let error = $state('')

  const load = () =>
    client.api
      .exportStatus()
      .then((res) => (now = res))
      .catch((e) => (error = errorText(e)))
  load()

  // it changes only while one is being made
  $effect(() => {
    if (now?.state !== 'preparing') return
    const t = setInterval(load, 3000)
    return () => clearInterval(t)
  })

  async function start(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      const { authKey } = await client.auth.authKey(client.e2e.email(), password)
      now = await client.api.startExport(authKey)
      password = ''
    } catch (err) {
      error =
        err instanceof ApiError && err.code === 'wrong_password'
          ? 'The password is wrong.'
          : errorText(err)
    }
    busy = false
  }
</script>

<section class="flex flex-col gap-3.5 border-b border-line py-6">
  <h2 class="text-lg font-bold">Your data</h2>
  <p class="text-sm text-ink-2">
    A zip with your profile, messages and files. Encrypted messages are in it as the server has
    them, still encrypted.
  </p>
  {#if now?.state === 'preparing'}
    <p class="text-sm" role="status">
      Preparing your copy… You can leave this page, Budgie writes to you when it is ready.
    </p>
  {:else if now?.state === 'ready'}
    <div class="flex flex-wrap items-center gap-3">
      <a class="btn btn-primary h-11 px-5" href="/api/me/export/file" download
        ><Icon name="download" size={18} />Download ({formatSize(now.size)})</a
      >
      <span class="text-xs text-meta"
        >{now.expires_at ? `Until ${formatTime(now.expires_at)}.` : ''}</span
      >
    </div>
  {:else if now}
    <form class="flex max-w-[420px] flex-col gap-3.5" onsubmit={start}>
      {#if now.state === 'failed'}<Problem
          text="The last copy could not be made. Try again."
        />{/if}
      <div class="flex flex-col gap-1.5">
        <label for="export-password" class="text-[13px] font-semibold">Password</label>
        <input
          id="export-password"
          class="input"
          type="password"
          autocomplete="current-password"
          required
          bind:value={password}
        />
      </div>
      <button class="btn h-11 self-start px-5" disabled={busy}
        >{busy ? 'Checking…' : 'Prepare a copy'}</button
      >
    </form>
  {/if}
  {#if error}<Problem text={error} />{/if}
</section>
