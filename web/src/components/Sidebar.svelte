<script lang="ts">
  import type { Channel } from '../lib/api'
  import { call } from '../lib/call.svelte'
  import { DND_ICON, DND_ICON_ON, dndOf, myDnd, whenText } from '../lib/dnd.svelte'
  import { errorText } from '../lib/api'
  import {
    badge,
    channelLabel,
    others as coreOthers,
    sortedChannels,
    totals,
  } from '@budgiechat/core'
  import { s } from '../lib/client.svelte'
  import { askPermission, notifications, supported } from '../lib/notify.svelte'
  import { currentRoute } from '../lib/router.svelte'
  import { app, unread } from '../lib/state.svelte'
  import Avatar from './Avatar.svelte'
  import CallCard from './CallCard.svelte'
  import CallPhone from './CallPhone.svelte'
  import DndCard from './DndCard.svelte'
  import DndMenu from './DndMenu.svelte'
  import Icon from './Icon.svelte'
  import Logo from './Logo.svelte'

  let { class: cls = '' }: { class?: string } = $props()

  const route = $derived(currentRoute())
  const openId = $derived(route.name === 'channel' || route.name === 'settings' ? route.id : '')
  let show = $state<'all' | 'channels' | 'people'>('all')
  const TABS = [
    ['all', 'All'],
    ['channels', 'Channels'],
    ['people', 'People'],
  ] as const

  // everything stays in its place, by name; new things are only bold
  const list = $derived(sortedChannels(s()))
  const rooms = $derived(list.filter((x) => x.ch.kind !== 'dm'))
  const dms = $derived(list.filter((x) => x.ch.kind === 'dm'))

  // a click on a list's name folds it; this browser remembers it
  const FOLD_KEY = 'budgie.folded'
  let folded = $state<string[]>(readFolded())

  function readFolded(): string[] {
    try {
      return JSON.parse(localStorage.getItem(FOLD_KEY) ?? '[]')
    } catch {
      return []
    }
  }

  function fold(name: string) {
    folded = folded.includes(name) ? folded.filter((n) => n !== name) : [...folded, name]
    try {
      localStorage.setItem(FOLD_KEY, JSON.stringify(folded))
    } catch {
      // private mode: it stays folded until the page reloads
    }
  }

  let dndOpen = $state(false)
  let dndRoot = $state<HTMLElement>()
  let dndButton = $state<HTMLButtonElement>()
  let dndError = $state('')

  // who is quiet in a dm of two, and until when
  function quietTitle(id: string): string {
    const d = dndOf(id)
    if (!d?.quiet) return ''
    return d.until ? `Do not disturb until ${whenText(d.until)}` : 'Do not disturb'
  }

  const others = (ch: Channel) => coreOthers(s(), ch)
  // group dms show first names, so more of them fit
  const label = (ch: Channel) => channelLabel(s(), ch)
</script>

{#snippet head(name: string, items: { ch: Channel }[])}
  {@const open = !folded.includes(name)}
  {@const t = totals(items)}
  <h2>
    <button
      class="flex h-8 w-full cursor-pointer items-center gap-1.5 rounded-lg px-2.5 text-xs font-bold text-meta hover:bg-hover"
      aria-expanded={open}
      onclick={() => fold(name)}
    >
      <Icon name={open ? 'chevron-down' : 'chevron-right'} size={14} />{name}
      {#if !open}
        <span class="ml-auto flex gap-1.5">
          {#if t.mentions}
            <span
              class="inline-flex h-6 min-w-7 items-center justify-center rounded-full bg-mention px-2 text-white"
              title="{t.mentions} mentions">@{badge(t.mentions)}</span
            >
          {/if}
          {#if t.count}
            <span
              class="inline-flex h-6 min-w-7 items-center justify-center rounded-full bg-unread px-2 text-white"
              title="{t.count} unread messages">{badge(t.count)}</span
            >
          {/if}
        </span>
      {/if}
    </button>
  </h2>
{/snippet}

{#snippet row(ch: Channel, title: string)}
  {@const count = unread(ch)}
  {@const mentions = ch.mention_count + ch.thread_mention_count}
  {@const open = ch.id === openId}
  {@const bold = !ch.muted && (count > 0 || ch.thread_unread > 0)}
  {@const people = others(ch)}
  {@const running = ch.id === call.channel ? undefined : call.calls[ch.id]}
  <a
    href="/c/{ch.id}"
    aria-current={open ? 'page' : undefined}
    class={[
      'flex h-9 items-center gap-2.5 rounded-[10px] px-2.5 text-sm max-md:h-12 max-md:gap-3 max-md:px-3 max-md:text-[15px]',
      open ? 'bg-accent/12 font-bold text-accent' : 'hover:bg-hover',
      !open && (ch.muted ? 'text-dim' : 'text-ink'),
      !open && bold && 'font-bold',
    ]}
  >
    {#if ch.kind !== 'dm'}
      <Icon
        name={ch.kind === 'private' ? 'lock' : 'hash'}
        size={18}
        class="max-md:size-5 {open || bold ? '' : ch.muted ? 'text-faint' : 'text-meta'}"
      />
      {#if ch.kind === 'private'}<span class="sr-only">private</span>{/if}
    {:else if people.length === 1}
      <Avatar userId={people[0]} size="xs" presence />
    {:else if people.length === 0}
      <Avatar userId={app.me!.id} size="xs" />
    {:else}
      <span
        aria-hidden="true"
        class="flex size-7 shrink-0 items-center justify-center rounded-lg bg-tile text-xs font-bold text-unread max-md:size-[30px]"
        >{people.length}</span
      >
    {/if}
    <span class="min-w-0 flex-1 truncate" {title}>{label(ch)}</span>
    {#if people.length === 1 && quietTitle(people[0])}
      <span class="flex shrink-0 text-new-ink" title={quietTitle(people[0])}
        ><Icon name={DND_ICON_ON} size={14} /><span class="sr-only">do not disturb</span></span
      >
    {/if}
    {#if ch.muted}
      <!-- as wide as a badge, so the icon lines up with the badges below -->
      <span class="flex w-7 shrink-0 justify-center max-md:w-[30px]"
        ><Icon name="bell-off" size={18} class="text-dim max-md:size-5" /></span
      >
      <span class="sr-only">muted</span>
    {/if}
    {#if ch.thread_unread > 0 && !mentions}
      <span class="text-xs font-semibold text-ink-2" title="Threads with new replies">
        {ch.thread_unread === 1 ? '1 thread' : `${ch.thread_unread} threads`}
      </span>
    {/if}
    {#if mentions > 0}
      <span
        class="inline-flex h-6 min-w-7 items-center justify-center rounded-full bg-mention px-2 text-xs font-bold text-white max-md:h-[26px] max-md:min-w-[30px]"
        title="{mentions} mentions">@{badge(mentions)}</span
      >
    {:else if count > 0}
      <span
        class="inline-flex h-6 min-w-7 items-center justify-center rounded-full bg-unread px-2 text-xs font-bold text-white max-md:h-[26px] max-md:min-w-[30px]"
        title="{count} unread messages">{badge(count)}</span
      >
    {/if}
    {#if running}
      <span
        class="inline-flex h-6 shrink-0 items-center gap-1 rounded-full bg-ok-bg px-2 text-xs font-bold text-ok-text max-md:h-[26px]"
        title="Call with {running.users.length === 1
          ? '1 person'
          : `${running.users.length} people`}"
        ><Icon name="telephone-fill" size={12} />{running.users.length}</span
      >
    {/if}
  </a>
{/snippet}

<nav
  aria-label="Conversations"
  class="flex w-80 shrink-0 flex-col gap-2.5 rounded-[20px] bg-panel px-2.5 pt-3.5 pb-2.5 {cls}"
>
  <div class="flex items-center gap-3 px-1">
    <Logo />
    <a
      href="/profile"
      title="Settings"
      aria-label="Settings and profile, {app.me?.display_name}"
      class="ml-auto flex size-10 items-center justify-center rounded-xl hover:bg-hover max-md:size-11"
    >
      <Avatar userId={app.me!.id} size="sm" presence />
    </a>
  </div>

  <div class="flex gap-1 rounded-[14px] bg-hover p-1" role="group" aria-label="Show">
    {#each TABS as [value, label] (value)}
      <button
        aria-pressed={show === value}
        onclick={() => (show = value)}
        class={[
          'h-9 flex-1 cursor-pointer rounded-[10px] text-[13px] max-md:h-10 max-md:text-sm',
          show === value
            ? 'bg-white font-bold text-ink shadow-[0_1px_3px_rgba(24,32,27,0.12)]'
            : 'font-semibold text-ink-2 hover:bg-white/60',
        ]}>{label}</button
      >
    {/each}
  </div>

  {#if supported && notifications.permission === 'default'}
    <div class="flex items-center gap-3 rounded-2xl bg-sage py-2 pr-2 pl-3.5">
      <Icon name="bell" size={20} class="text-ink-2" />
      <span class="flex-1 text-[13px] leading-snug">Get notified while this tab is open</span>
      <button class="btn btn-primary" onclick={askPermission}>Turn on</button>
    </div>
  {/if}

  <div class="min-h-0 flex-1 space-y-3.5 overflow-y-auto">
    {#if show !== 'people'}
      <section class="space-y-0.5">
        {@render head('Channels', rooms)}
        {#if !folded.includes('Channels')}
          {#each rooms as { ch, title } (ch.id)}
            {@render row(ch, title)}
          {:else}
            <p class="px-2.5 text-sm text-meta">No channels yet.</p>
          {/each}
        {/if}
      </section>
    {/if}
    {#if show !== 'channels'}
      <section class="space-y-0.5">
        {@render head('People', dms)}
        {#if !folded.includes('People')}
          {#each dms as { ch, title } (ch.id)}
            {@render row(ch, title)}
          {:else}
            <p class="px-2.5 text-sm text-meta">No messages yet.</p>
          {/each}
        {/if}
      </section>
    {/if}
  </div>

  <CallCard class="empty:hidden max-md:hidden" />
  <CallPhone />

  <div bind:this={dndRoot} class="relative flex flex-col gap-2.5">
    <DndCard
      onopen={() => (dndOpen = !dndOpen)}
      onerror={(e) => {
        dndError = errorText(e)
        dndOpen = true
      }}
    />
    <!-- on a phone the buttons sit on a bar of their own -->
    <div
      class="flex gap-2 pt-1 max-md:-mx-2.5 max-md:border-t max-md:border-line max-md:px-4 max-md:pt-2.5 max-md:pb-1.5"
    >
      <a class="btn btn-primary flex-1" href="/dm/new"><Icon name="pen" size={18} />New message</a>
      <a class="btn-icon" href="/browse" aria-label="Browse channels" title="Browse channels"
        ><Icon name="compass" /></a
      >
      <a class="btn-icon" href="/reminders" aria-label="Reminders" title="Reminders"
        ><Icon name="alarm" /></a
      >
      <button
        bind:this={dndButton}
        class={[
          'btn-icon',
          myDnd()
            ? 'border-quiet-line bg-new-bg text-new-ink hover:bg-new-bg'
            : dndOpen && 'bg-hover',
        ]}
        aria-label="Do not disturb"
        title="Do not disturb"
        aria-haspopup="menu"
        aria-expanded={dndOpen}
        onclick={() => {
          dndError = ''
          dndOpen = !dndOpen
        }}><Icon name={myDnd() ? DND_ICON_ON : DND_ICON} /></button
      >
    </div>
    {#if dndOpen}
      <DndMenu
        root={dndRoot!}
        problem={dndError}
        onclose={(back) => {
          dndOpen = false
          dndError = ''
          if (back) dndButton?.focus()
        }}
      />
    {/if}
  </div>
</nav>
