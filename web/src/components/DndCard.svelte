<script lang="ts">
  import { DND_ICON_ON, endDnd, minutesTo, myDnd, waited, whenText } from '../lib/dnd.svelte'
  import Icon from './Icon.svelte'

  // In the sidebar while do not disturb runs, so nobody forgets it is on.
  let { onopen, onerror }: { onopen: () => void; onerror: (e: unknown) => void } = $props()

  const d = $derived(myDnd())
  const inBreak = $derived(!!d?.focus && !d.quiet)
  // the end of focus can come before the end of this round
  const lastStretch = $derived(!!d?.until && !!d.phaseEnd && d.until <= d.phaseEnd)
  const line = $derived.by(() => {
    if (!d) return ''
    if (!d.focus) return d.until ? `until ${whenText(d.until)}` : 'until you turn it off'
    const end = lastStretch ? d.until! : d.phaseEnd!
    if (d.quiet) return `${minutesTo(end)} min ${lastStretch ? 'left' : 'until the break'}`
    const n = waited()
    const note = n ? ` · ${n === 1 ? '1 message' : `${n} messages`} waited` : ''
    return `${minutesTo(end)} min${note}`
  })
</script>

{#if d}
  <div
    role="status"
    class={[
      'relative flex items-center gap-1 rounded-[14px] border py-1 pr-1 pl-3',
      inBreak ? 'border-ok-line bg-ok-bg' : 'border-quiet-line bg-quiet',
    ]}
  >
    <button
      class="flex min-h-11 min-w-0 flex-1 cursor-pointer items-center gap-2.5 pb-0.5 text-left"
      onclick={onopen}
    >
      <Icon
        name={inBreak ? 'cup' : DND_ICON_ON}
        size={18}
        class={inBreak ? 'text-ok-text' : 'text-new-ink'}
      />
      <span class="flex min-w-0 flex-col">
        <span class="truncate text-[13px] font-bold">
          {d.focus ? (d.quiet ? 'Focus: quiet' : 'Focus: break') : 'Do not disturb'}
        </span>
        <span class="truncate text-xs text-ink-2">{line}</span>
      </span>
    </button>
    <button
      class="btn-ghost size-10 hover:bg-white/60"
      aria-label="Turn off"
      title="Turn off"
      onclick={() => endDnd().catch(onerror)}><Icon name="x" size={14} /></button
    >
    {#if d.focus}
      <span
        aria-hidden="true"
        class={[
          'absolute inset-x-3 bottom-[5px] h-[3px] rounded-sm',
          inBreak ? 'bg-ok-line' : 'bg-quiet-line',
        ]}
      >
        <span
          class={['block h-full rounded-sm', inBreak ? 'bg-online' : 'bg-away']}
          style:width="{d.progress * 100}%"
        ></span>
      </span>
    {/if}
  </div>
{/if}
