<script lang="ts">
  import { againLabel } from '@budgiechat/core'
  import {
    call,
    callerText,
    clearError,
    client,
    dismiss,
    joinCall,
    ringing,
  } from '../lib/call.svelte'
  import { DND_ICON_ON, myDnd } from '../lib/dnd.svelte'
  import { app } from '../lib/state.svelte'
  import CallFace from './CallFace.svelte'
  import Icon from './Icon.svelte'

  // What is about a call but not in one: a dm that rings, a call that ended.
  const again = $derived(call.error && !call.channel && call.last ? againLabel(call.error) : '')

  const group = (id: string) => (app.channels[id]?.member_ids?.length ?? 0) > 2
</script>

{#each ringing() as c (c.channel_id)}
  <div
    role="alert"
    class="flex flex-col gap-2.5 rounded-2xl border-[1.5px] border-accent bg-white p-3 shadow-[0_10px_28px_rgba(24,32,27,0.14)]"
  >
    <div class="flex items-center gap-2.5">
      <CallFace id={c.users[0].id} talking />
      <div class="flex min-w-0 flex-col">
        <span class="truncate text-sm font-bold">{callerText(c)}</span>
        <span class="text-xs text-meta"
          >{group(c.channel_id) ? 'Group message' : 'Direct message'}</span
        >
      </div>
    </div>
    {#if myDnd()?.quiet}
      <p class="flex items-center gap-1.5 text-xs text-new-ink">
        <Icon name={DND_ICON_ON} size={12} />No sound: do not disturb is on.
      </p>
    {/if}
    <div class="flex gap-2">
      <button class="btn btn-primary flex-1" onclick={() => joinCall(c.channel_id)}>
        <Icon name="telephone-fill" size={18} />Join
      </button>
      <button class="btn" onclick={() => dismiss(c.channel_id)}>Not now</button>
    </div>
  </div>
{/each}

{#if call.error && !call.channel}
  <div role="status" class="flex flex-col gap-2.5 rounded-2xl border border-edge bg-white p-3">
    <p class="text-[13px] leading-snug">{call.error}</p>
    <div class="flex gap-2">
      {#if again}
        <button class="btn btn-primary h-9 flex-1" onclick={() => client.join(call.last!)}
          >{again}</button
        >
      {/if}
      <button class={['btn h-9', !again && 'flex-1']} onclick={clearError}>Close</button>
    </div>
  </div>
{/if}
