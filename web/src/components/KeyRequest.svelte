<script lang="ts">
  // Someone in this dm lost their password and asks for the keys of their
  // older messages. The code they read out shows it is really them.
  import { errorText } from '../lib/api'
  import { decline, giveBack, type KeyRequest } from '../lib/e2e.svelte'
  import { nameOf } from '../lib/state.svelte'
  import Icon from './Icon.svelte'

  let { r }: { r: KeyRequest } = $props()

  let code = $state('')
  let error = $state('')
  let busy = $state(false)
  let done = $state(0)
  const name = $derived(nameOf(r.user_id))

  async function give(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      if (!(await giveBack(r, code, (n) => (done = n)))) {
        error = `The code does not match. Do not give the messages back unless ${name} reads you this same code.`
      }
    } catch (err) {
      error = errorText(err)
    }
    busy = false
  }
</script>

<form class="check-card flex-col items-stretch" onsubmit={give}>
  <p class="flex items-start gap-2">
    <Icon name="shield-check" size={18} class="text-accent" />
    <span>
      {name} set a new password and asks for the keys of their older messages here. Call them, or meet,
      and type the 20 digit code on their screen. Do not take the code from a message: whoever could reset
      {name}'s password could write that too.
    </span>
  </p>
  <div class="flex flex-wrap items-center gap-2">
    <label class="sr-only" for="restore-{r.channel_id}-{r.user_id}">Code from {name}</label>
    <input
      id="restore-{r.channel_id}-{r.user_id}"
      class="input h-9 w-64 font-mono"
      inputmode="numeric"
      autocomplete="off"
      placeholder="00000 00000 00000 00000"
      required
      bind:value={code}
      oninput={() =>
        (code = code
          .replace(/\D/g, '')
          .slice(0, 20)
          .replace(/(\d{5})(?=\d)/g, '$1 '))}
    />
    <button class="btn h-9" disabled={busy}
      >{busy ? `Giving back… ${done}` : 'Give the messages back'}</button
    >
    <button type="button" class="btn h-9" disabled={busy} onclick={() => decline(r)}>Decline</button
    >
  </div>
  {#if error}<p class="text-error-text" role="alert">{error}</p>{/if}
</form>
