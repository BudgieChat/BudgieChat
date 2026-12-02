<script lang="ts">
  import type { Message } from '../lib/api'
  import { callLineText, clock } from '@budgiechat/core'
  import { call, joinCall } from '../lib/call.svelte'
  import { app, nameOf } from '../lib/state.svelte'
  import Icon from './Icon.svelte'

  // A call in the conversation. Join comes from the running calls, not from the line:
  // a call that went down with the server has no ended line.
  let {
    m,
    last,
    canCall,
  }: {
    m: Message
    last: boolean // no later line in the list, so this is the one to act on
    canCall: boolean
  } = $props()

  const line = $derived(m.call!)
  const id = $derived(m.channel_id)
  const me = $derived(app.me!.id)
  const ch = $derived(app.channels[id])
  const others = $derived((ch?.member_ids ?? []).filter((u) => u !== me))
  const other = $derived(ch?.kind === 'dm' && others.length === 1 ? others[0] : undefined)
  const text = $derived(callLineText(line, me, nameOf, other, clock(m.created_at)))

  const action = $derived.by(() => {
    if (!last || !canCall || call.channel === id) return ''
    if (line.event === 'started') return call.calls[id] ? 'Join' : ''
    if (!line.missed || call.calls[id]) return ''
    return line.by === me ? 'Call again' : 'Call back'
  })
</script>

<div class="flex items-center gap-2.5 py-1 text-xs font-semibold text-ink-2">
  <span aria-hidden="true" class="h-px flex-1 bg-line"></span>
  <Icon name={line.missed ? 'telephone-x' : 'telephone'} size={14} />
  <span class="text-center">
    {text}
    {#if action}
      <button class="link ml-1 cursor-pointer" onclick={() => joinCall(id)}>{action}</button>
    {/if}
  </span>
  <span aria-hidden="true" class="h-px flex-1 bg-line"></span>
</div>
