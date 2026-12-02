<script lang="ts">
  import { errorText } from '../lib/api'
  import {
    endDnd,
    focusChoice,
    FOCUS_TIMES,
    myDnd,
    PLAIN_TIMES,
    startDnd,
    whenText,
  } from '../lib/dnd.svelte'
  import { clock } from '@budgiechat/core'
  import { app } from '../lib/state.svelte'
  import DndKind from './DndKind.svelte'
  import Icon from './Icon.svelte'
  import Problem from './Problem.svelte'

  // The do not disturb section of Settings.
  const d = $derived(myDnd())
  let picked = $state(false) // Focus picked while it is off
  const focus = $derived(d ? d.focus : picked)
  let error = $state('')

  async function run(action: () => Promise<void>) {
    error = ''
    try {
      await action()
    } catch (e) {
      error = errorText(e)
    }
  }

  // while it runs a switch keeps the end time; the server starts the rounds again
  function pickKind(f: boolean) {
    if (!d) picked = f
    else if (f !== d.focus) run(() => startDnd(d.until, f))
  }

  const OFF_TEXT = {
    plain:
      'Pause notifications for a while. No notifications and no pushes come; unread counts still grow.',
    focus:
      '25 quiet minutes, then a 5 minute break, again and again. What waited comes as one notification when the break begins.',
  }
  const ends = $derived(d?.until ? ` Focus ends at ${whenText(d.until)}.` : '')
</script>

<section class="flex flex-col gap-3 border-b border-line py-6">
  <div class="flex items-center gap-2.5">
    <h2 class="text-lg font-bold">Do not disturb</h2>
    {#if !d}
      <span class="chip bg-hover text-ink-2">Off</span>
    {:else if !d.focus}
      <span class="chip bg-new-bg text-new-ink">On</span>
    {:else if d.quiet}
      <span class="chip bg-new-bg text-new-ink">Focus: quiet</span>
    {:else}
      <span class="chip bg-ok-bg text-ok-text">Focus: break</span>
    {/if}
  </div>
  <DndKind class="w-fit" {focus} onpick={pickKind} />
  <p class="text-sm leading-normal text-ink-2">
    {#if !d}
      {focus ? OFF_TEXT.focus : OFF_TEXT.plain}
    {:else if !d.focus}
      {d.until ? `On until ${whenText(d.until)}.` : 'On until you turn it off.'} No notifications and
      no pushes come; unread counts still grow.
    {:else if d.quiet}
      Quiet until {clock(d.phaseEnd!.toISOString())}, then a 5 minute break.{ends}
    {:else}
      Break until {clock(d.phaseEnd!.toISOString())}. Notifications come as usual.{ends}
    {/if}
  </p>
  {#if d?.focus}
    <!-- one round: 25 minutes, then 5 -->
    <div class="flex max-w-[460px] gap-[3px] py-0.5" aria-hidden="true">
      <div class="h-2 flex-[25] overflow-hidden rounded bg-quiet-line">
        <div class="h-full bg-away" style:width="{d.quiet ? d.progress * 100 : 100}%"></div>
      </div>
      <div class="h-2 flex-[5] overflow-hidden rounded bg-ok-line">
        <div class="h-full bg-online" style:width="{d.quiet ? 0 : d.progress * 100}%"></div>
      </div>
    </div>
  {/if}
  {#if focusChoice() === 'pro' && d?.lost}
    <p class="flex items-center gap-2 text-[13px] text-new-ink">
      <Icon name="alert" size={16} />Breaks stopped because the Pro license ended.
    </p>
  {:else if focusChoice() === 'pro'}
    <p class="text-[13px] leading-normal text-ink-2">
      Focus comes with Budgie Pro.
      {#if app.me?.role === 'admin'}
        <a class="link" href="/admin">Add a license in Admin</a>
      {:else}
        Ask an admin to add a license.
      {/if}
    </p>
  {/if}
  <div class="flex flex-wrap gap-2">
    {#each focus ? FOCUS_TIMES : PLAIN_TIMES as t (t.label)}
      <button class="btn" onclick={() => run(() => startDnd(t.at(), focus))}>{t.label}</button>
    {/each}
    {#if d}<button class="btn btn-primary" onclick={() => run(endDnd)}>Turn off</button>{/if}
  </div>
  {#if error}<Problem text={error} />{/if}
</section>
