<script lang="ts">
  import { errorText } from '../lib/api'
  import { endDnd, FOCUS_TIMES, myDnd, PLAIN_TIMES, startDnd, whenText } from '../lib/dnd.svelte'
  import { clock } from '@budgiechat/core'
  import DndKind from './DndKind.svelte'
  import Problem from './Problem.svelte'

  // Do not disturb from anywhere: opens upward from its button or the card.
  // back: focus goes back to the button, as when a menu closes with Escape.
  let {
    root,
    problem = '',
    onclose,
  }: { root: HTMLElement; problem?: string; onclose: (back: boolean) => void } = $props()

  const d = $derived(myDnd())
  let picked = $state(false) // Focus picked while it is off
  const focus = $derived(d ? d.focus : picked)
  let error = $state('')
  const shown = $derived(error || problem)
  const times = $derived(focus ? FOCUS_TIMES : PLAIN_TIMES.filter((t) => t.label !== '1 week'))
  const ends = $derived(d?.until ? ` Focus ends at ${whenText(d.until)}.` : '')
  const line = $derived.by(() => {
    if (!d) return ''
    if (!d.focus) return d.until ? `On until ${whenText(d.until)}.` : 'On until you turn it off.'
    const at = clock(d.phaseEnd!.toISOString())
    return (d.quiet ? `Quiet until ${at}.` : `Break until ${at}.`) + ends
  })

  async function run(action: () => Promise<void>, close = true) {
    error = ''
    try {
      await action()
      if (close) onclose(true)
    } catch (e) {
      error = errorText(e)
    }
  }

  // while it runs a switch keeps the end time and the menu stays
  function pickKind(f: boolean) {
    if (!d) picked = f
    else if (f !== d.focus) run(() => startDnd(d.until, f), false)
  }

  $effect(() => {
    const outside = (e: PointerEvent) => {
      if (!root.contains(e.target as Node)) onclose(false)
    }
    document.addEventListener('pointerdown', outside)
    return () => document.removeEventListener('pointerdown', outside)
  })

  function onkey(e: KeyboardEvent) {
    const items = [
      ...(e.currentTarget as HTMLElement).querySelectorAll<HTMLElement>('[role=menuitem]'),
    ]
    const i = items.indexOf(document.activeElement as HTMLElement)
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      items[(i + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length]?.focus()
    } else if (e.key === 'Escape') {
      onclose(true)
    }
  }

  const ITEM =
    'flex h-10 w-full cursor-pointer items-center gap-3 rounded-[10px] px-3 text-left text-sm font-semibold hover:bg-hover max-md:h-12'
</script>

<div
  role="menu"
  tabindex="-1"
  aria-label="Do not disturb"
  class="absolute right-0 bottom-full z-20 mb-1 flex w-72 max-w-full flex-col gap-1 rounded-[14px] border border-edge bg-white p-2 shadow-[0_14px_32px_rgba(24,32,27,0.16)]"
  onkeydown={onkey}
>
  <span class="px-3 pt-0.5 pb-1 text-xs font-bold text-meta">Do not disturb</span>
  <DndKind class="mx-0.5 mb-1" {focus} onpick={pickKind} />
  {#if line}<p class="px-3 pt-0.5 pb-1 text-xs leading-normal text-ink-2">{line}</p>{/if}
  {#each times as t, i (t.label)}
    <button
      role="menuitem"
      class={ITEM}
      {@attach (el) => {
        if (i === 0) el.focus()
      }}
      onclick={() => run(() => startDnd(t.at(), focus))}>{t.label}</button
    >
  {/each}
  {#if d}
    <span aria-hidden="true" class="mx-1.5 my-1 h-px bg-line"></span>
    <button role="menuitem" class={ITEM} onclick={() => run(endDnd)}>Turn off</button>
  {/if}
  {#if shown}<Problem class="px-3 py-1" text={shown} />{/if}
</div>
