<script lang="ts">
  import { NICK_TAKEN, nickProblem, normNick, suggestNick } from '@budgiechat/core'

  // The username of a sign-up form. It follows the name until the person types
  // in it; rule errors show after leaving the field or a submit, not mid-word.
  let { name }: { name: string } = $props()

  let input = $state<HTMLInputElement>()
  let typed = $state<string | null>(null)
  let left = $state(false)
  let taken = $state(false)
  const value = $derived(typed ?? suggestNick(name))
  export const nick = () => normNick(value)
  const error = $derived(taken ? NICK_TAKEN : left ? nickProblem(nick()) : '')

  // check is for the page's submit: false when the nick cannot go, and the field says why
  export function check(): boolean {
    left = true
    if (!nickProblem(nick())) return true
    input?.focus()
    return false
  }

  // markTaken shows a 409 nick_taken from the server
  export function markTaken() {
    taken = true
    input?.focus()
  }
</script>

<div class="flex flex-col gap-1.5">
  <label for="nick" class="text-[13px] font-semibold">Username</label>
  <div class="relative">
    <span
      class="pointer-events-none absolute top-1/2 left-3.5 -translate-y-1/2 text-meta"
      aria-hidden="true">@</span
    >
    <input
      bind:this={input}
      id="nick"
      class={['input w-full pl-8', error && 'border-error focus:border-error']}
      autocomplete="off"
      autocapitalize="none"
      spellcheck="false"
      maxlength="15"
      aria-invalid={!!error}
      aria-describedby="nick-help"
      {value}
      oninput={(e) => {
        typed = e.currentTarget.value.replace(/[A-Z]/g, (c) => c.toLowerCase())
        e.currentTarget.value = typed
        taken = false
      }}
      onblur={() => (left = true)}
    />
  </div>
  {#if error}
    <span id="nick-help" class="text-[13px] font-semibold text-error-text">{error}</span>
  {:else}
    <span id="nick-help" class="text-[13px] text-meta"
      >People mention you with this. 2 to 15 characters: a-z, 0-9, . and _</span
    >
  {/if}
</div>
