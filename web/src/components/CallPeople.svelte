<script lang="ts">
  import { callOrder } from '@budgiechat/core'
  import { call, here } from '../lib/call.svelte'
  import { app, nameOf } from '../lib/state.svelte'
  import CallFace from './CallFace.svelte'
  import Icon from './Icon.svelte'

  // Everyone in the call I am in.
  let { rowClass = 'min-h-11' }: { rowClass?: string } = $props()

  const users = $derived(callOrder(here()?.users ?? [], call.speaking, here()?.sharer))
</script>

<ul class="flex flex-col gap-0.5">
  {#each users as u (u.id)}
    {@const talking = call.speaking.includes(u.id)}
    <li class="flex items-center gap-2.5 rounded-[10px] px-2 {rowClass}">
      <CallFace id={u.id} {talking} />
      <span class={['min-w-0 flex-1 truncate text-sm', talking && 'font-bold']}>
        {nameOf(u.id)}
        {#if u.id === app.me?.id}<span class="font-normal text-meta">(you)</span>{/if}
      </span>
      {#if talking}
        <span class="text-xs font-semibold text-accent">Talking</span>
      {:else if u.id === here()?.sharer}
        <span class="inline-flex items-center gap-1 text-xs font-semibold text-accent"
          ><Icon name="display" size={14} />Sharing</span
        >
      {:else if u.muted}
        <span class="inline-flex items-center gap-1 text-xs text-error-text"
          ><Icon name="mic-mute" size={14} />Muted</span
        >
      {/if}
    </li>
  {/each}
</ul>
