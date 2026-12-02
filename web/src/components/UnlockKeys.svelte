<script lang="ts">
  // Asks for the password once on a device that has no keys for encrypted
  // messages yet.
  import { errorText } from '../lib/api'
  import { retryFailed, tampered, unlock } from '../lib/e2e.svelte'
  import Icon from './Icon.svelte'

  let password = $state('')
  let error = $state('')
  let busy = $state(false)

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      await unlock(password)
      password = ''
      retryFailed()
    } catch (err) {
      error = errorText(err)
    }
    busy = false
  }
</script>

{#if tampered()}
  <p
    class="flex items-center gap-2 border-b border-alarm-line bg-error-bg px-6 py-2.5 text-sm font-semibold text-alarm-ink max-md:px-4"
    role="alert"
  >
    <Icon name="shield" size={18} class="text-error-text" />
    The server lists a key as yours that your password did not make. Encrypted messages stay off on this
    device: someone may have changed the server.
  </p>
{:else}
  <form
    class="flex flex-wrap items-center gap-2 border-b border-line bg-white px-6 py-2.5 text-sm text-ink max-md:px-4"
    onsubmit={submit}
  >
    <Icon name="lock" size={18} class="text-accent" />
    <label for="unlock-password" class="font-semibold"
      >Enter your password to read encrypted messages here.</label
    >
    <input
      id="unlock-password"
      class="input h-9 w-56"
      type="password"
      autocomplete="current-password"
      required
      bind:value={password}
    />
    <button class="btn h-9" disabled={busy}>{busy ? 'Opening…' : 'Open'}</button>
    {#if error}<span class="text-error-text" role="alert">{error}</span>{/if}
  </form>
{/if}
