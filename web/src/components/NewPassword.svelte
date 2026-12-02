<script lang="ts">
  import { passwordOk, RULES } from '@budgiechat/core'
  import Icon from './Icon.svelte'

  // A field for a new password. Its rules show from the start and fill in while typing.
  let {
    value = $bindable(''),
    id = 'password',
    label = 'Password',
  }: { value?: string; id?: string; label?: string } = $props()

  let input = $state<HTMLInputElement>()
  let eye = $state<HTMLButtonElement>()
  let shown = $state(false)
  let left = $state(false) // left the field or pressed the button: what is missing turns red

  $effect(() => {
    if (!value) left = false
  })

  // check is for the page's submit: false when the password cannot go, and the field says why
  export function check(): boolean {
    if (passwordOk(value)) {
      shown = false
      return true
    }
    left = true
    input?.focus()
    return false
  }
</script>

<div class="flex flex-col gap-1.5">
  <label for={id} class="text-[13px] font-semibold">{label}</label>
  <div class="relative">
    <input
      bind:this={input}
      {id}
      class={['input pr-12', left && !passwordOk(value) && 'border-error focus:border-error']}
      type={shown ? 'text' : 'password'}
      autocomplete="new-password"
      autocapitalize="off"
      spellcheck="false"
      required
      aria-describedby="{id}-rules"
      bind:value
      onblur={(e) => {
        if (value && e.relatedTarget !== eye) left = true
      }}
    />
    <button
      bind:this={eye}
      type="button"
      class="btn-ghost absolute top-0.5 right-0.5 size-10 text-ink-2"
      aria-label={shown ? 'Hide password' : 'Show password'}
      title={shown ? 'Hide password' : 'Show password'}
      onmousedown={(e) => e.preventDefault()}
      onclick={() => (shown = !shown)}><Icon name={shown ? 'eye' : 'eye-off'} size={18} /></button
    >
  </div>
  <ul id="{id}-rules" class="mt-0.5 flex flex-wrap gap-x-3.5 gap-y-0.5">
    {#each RULES as r (r.label)}
      {@const met = r.ok(value)}
      {@const miss = !met && left}
      <li
        class={[
          'flex items-center gap-1.5 text-[13px] leading-5 whitespace-nowrap',
          met ? 'text-ok-text' : miss ? 'font-semibold text-error-text' : 'text-meta',
        ]}
      >
        <Icon
          name={met ? 'ok' : miss ? 'alert-fill' : 'circle'}
          size={14}
          class={met ? 'text-online' : ''}
        />{r.label}<span class="sr-only">{met ? ', done' : ', still needed'}</span>
      </li>
    {/each}
  </ul>
</div>
