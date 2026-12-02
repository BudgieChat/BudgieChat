<script lang="ts">
  import { call, callName, client, here } from '../lib/call.svelte'
  import { nameOf } from '../lib/state.svelte'
  import CallFace from './CallFace.svelte'
  import CallNote from './CallNote.svelte'
  import CallNotice from './CallNotice.svelte'
  import Icon from './Icon.svelte'

  // On a phone there is no sidebar: the call is a bar over the composer, on every
  // page. A tap opens the call page.
  let { class: cls = '' }: { class?: string } = $props()

  const users = $derived(here()?.users ?? [])
  const talking = $derived(users.filter((u) => call.speaking.includes(u.id)))
  const line = $derived.by(() => {
    if (call.status === 'joining' || call.status === 'connecting') return 'Connecting…'
    if (call.status === 'reconnecting') return 'Reconnecting…'
    if (!talking.length) return ''
    const names = talking.map((u) => nameOf(u.id)).join(', ')
    return `${names} ${talking.length === 1 ? 'is' : 'are'} talking`
  })
  const count = $derived(users.length === 1 ? '1 person' : `${users.length} people`)
  const face = $derived(talking[0] ?? users[0])
</script>

<div class="flex flex-col gap-2 empty:hidden md:hidden {cls}">
  <CallNotice />
  {#if call.channel}
    <CallNote />
    <div
      role="region"
      aria-label="Call"
      class="flex items-center gap-2 rounded-2xl border border-mine-line bg-mine p-2 pl-3"
    >
      <a href="/call" class="flex min-w-0 flex-1 items-center gap-2.5 text-ink no-underline">
        {#if face}<CallFace id={face.id} talking={talking.length > 0} />{/if}
        <span class="flex min-w-0 flex-col">
          <span class="truncate text-sm font-bold">{callName(call.channel)} · {count}</span>
          {#if line}<span class="truncate text-xs text-ink-2">{line}</span>{/if}
        </span>
      </a>
      <button
        class={[
          'btn-icon',
          call.muted && 'border-alarm-line bg-error-bg text-error-text hover:bg-error-bg',
        ]}
        aria-pressed={call.muted}
        aria-label={call.muted ? 'Unmute' : 'Mute'}
        title={call.muted ? 'Unmute' : 'Mute'}
        onclick={() => client.toggleMute()}
        ><Icon name={call.muted ? 'mic-mute-fill' : 'mic'} /></button
      >
      <button
        class="btn-icon border-alarm-line text-error-text hover:bg-error-bg"
        aria-label="Leave the call"
        title="Leave"
        onclick={() => client.leave()}><Icon name="telephone-x" /></button
      >
    </div>
  {/if}
</div>
