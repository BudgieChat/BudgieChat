<script lang="ts">
  import { tick, untrack } from 'svelte'
  import Avatar from '../components/Avatar.svelte'
  import CallLine from '../components/CallLine.svelte'
  import CallPhone from '../components/CallPhone.svelte'
  import CallScreen from '../components/CallScreen.svelte'
  import Composer from '../components/Composer.svelte'
  import DropZone from '../components/DropZone.svelte'
  import HeaderMenu from '../components/HeaderMenu.svelte'
  import Icon from '../components/Icon.svelte'
  import Message from '../components/Message.svelte'
  import PageProblem from '../components/PageProblem.svelte'
  import PendingMessage from '../components/PendingMessage.svelte'
  import Problem from '../components/Problem.svelte'
  import Thread from '../components/Thread.svelte'
  import { errorText, type PublicChannel } from '../lib/api'
  import { client, s } from '../lib/client.svelte'
  import { call, joinCall, watchedSharer } from '../lib/call.svelte'
  import { DND_ICON_ON, dndOf, whenText } from '../lib/dnd.svelte'
  import {
    clock,
    badge,
    dayLabel,
    rows,
    canCall as coreCanCall,
    canWrite as coreCanWrite,
    firstNewId as firstNewIdOf,
    isBudgieDm,
    others as coreOthers,
    readUpTo as coreReadUpTo,
  } from '@budgiechat/core'
  import KeyRequest from '../components/KeyRequest.svelte'
  import {
    active,
    askAgain,
    changed,
    closeMine,
    e2e,
    encrypts,
    myCode,
    myKey,
    unconfirmed,
    trust,
  } from '../lib/e2e.svelte'
  import { navigate } from '../lib/router.svelte'
  import {
    app,
    channelTitle,
    loadOlder,
    nameOf,
    openChannel,
    pages,
    pending,
    viewKey,
  } from '../lib/state.svelte'

  let { id, rootId }: { id: string; rootId?: string } = $props()

  const ch = $derived(app.channels[id]) // undefined when I am not a member
  const page = $derived(pages.get(id))
  const unsent = $derived(pending.get(viewKey(id)) ?? [])
  // budgie's dm is read only
  const budgie = $derived(isBudgieDm(s(), ch))
  const canWrite = $derived(coreCanWrite(s(), ch))
  let outside = $state<PublicChannel>() // a public channel I am not in
  let error = $state('')
  let loadingOlder = $state(false)
  let composer: Composer | undefined = $state()

  const title = $derived(ch ? channelTitle(ch) : outside ? '#' + outside.name : '')
  const name = $derived(ch?.kind === 'dm' ? title : (ch?.name ?? outside?.name ?? ''))
  const others = $derived(ch ? coreOthers(s(), ch) : [])
  // not in notes to yourself: nobody to talk to
  const canCall = $derived(coreCanCall(s(), ch))
  // on a phone this one leaves room for only one more button
  const callButton = $derived(canCall && call.channel !== id)
  const watching = $derived(call.channel === id && !!watchedSharer() && !call.screenHidden)
  const keyChanged = $derived(changed(ch))
  const keyFresh = $derived(unconfirmed(ch))

  // a dm of two in do not disturb says so in place of online
  const quietLine = $derived.by(() => {
    const d = others.length === 1 ? dndOf(others[0]) : null
    if (!d?.quiet) return null
    if (!d.focus) return 'Do not disturb' + (d.until ? ` until ${whenText(d.until)}` : '')
    const end = d.until ? ` until ${whenText(d.until)}` : ''
    return d.until && d.until <= d.phaseEnd!
      ? `Focus${end}`
      : `Focus${end} · next break ${clock(d.phaseEnd!.toISOString())}`
  })

  const subtitle = $derived.by(() => {
    if (!ch) return outside ? 'Public channel' : ''
    const parts = [
      ch.kind === 'public'
        ? 'Public channel'
        : ch.kind === 'private'
          ? 'Private channel'
          : budgie
            ? 'Your reminders'
            : others.length === 1
              ? (quietLine ??
                (app.presence[others[0]] ?? 'offline').replace(/^./, (c) => c.toUpperCase()))
              : others.length
                ? 'Group message'
                : 'Notes to yourself',
    ]
    // a dm that will encrypt says so before its first message too
    if (ch.kind === 'dm') parts.push(encrypts(ch) ? 'encrypted' : 'not encrypted')
    if (ch.muted) parts.push('muted')
    if (ch.archived) parts.push('archived')
    return parts.join(' · ')
  })

  // the "New" line sits above what was unread when the channel opened
  const readUpTo = untrack(() => coreReadUpTo(app.channels[id]))
  const firstNewId = $derived(firstNewIdOf(page?.list ?? [], readUpTo, app.me?.id))

  const list = $derived(rows(page?.list ?? [], unsent, app.me!.id, firstNewId))
  // unread when the channel opened; the page may hold only the last part of it
  const newCount = untrack(() => (readUpTo === null ? 0 : app.channels[id].last_seq - readUpTo))

  // pills: one jumps up to the New line, one goes back down to the latest message
  let scroller: HTMLDivElement | undefined = $state()
  let newLine: HTMLDivElement | undefined = $state()
  let newAbove = $state(false)
  let seenNew = $state(false)
  let away = $state(false)
  let awaySeq = $state(0)
  const lastSeq = $derived(page?.list.at(-1)?.seq ?? 0)
  const cameIn = $derived(away ? (page?.list.filter((m) => m.seq! > awaySeq).length ?? 0) : 0)

  function onScroll() {
    if (!scroller) return
    const top = scroller.getBoundingClientRect().top
    // column-reverse: scrollTop is 0 at the bottom and negative above it
    const up = Math.abs(scroller.scrollTop) > 240
    if (up && !away) awaySeq = lastSeq
    away = up
    if (newLine) {
      newAbove = newLine.getBoundingClientRect().bottom < top
      if (!newAbove) seenNew = true
    }
    // a day label that sticks under the header gets a shadow
    for (const d of scroller.querySelectorAll<HTMLElement>('[data-day]')) {
      d.toggleAttribute('data-stuck', d.getBoundingClientRect().top <= top + 9)
    }
  }

  // my own new message is shown at the bottom, wherever the list was scrolled
  let sentBefore = 0
  $effect(() => {
    const n = unsent.length
    if (n > sentBefore) scroller?.scrollTo({ top: 0 })
    sentBefore = n
  })

  // check again when messages come in or older ones load
  $effect(() => {
    void list.length
    tick().then(onScroll)
  })

  const member = $derived(!!ch)
  $effect(() => {
    void id
    void member // tracked, so a join or leave loads again
    untrack(open)
  })

  function open() {
    error = ''
    openChannel(id).catch((e) => (error = errorText(e)))
  }

  // its name comes from the browse list when I am not in it
  $effect(() => {
    if (ch) return
    client.state
      .browse()
      .then((channels) => (outside = channels.find((c) => c.id === id)))
      .catch(() => {})
  })

  async function join() {
    try {
      await client.state.joinChannel(id)
    } catch (e) {
      error = errorText(e)
    }
  }

  async function older() {
    loadingOlder = true
    try {
      await loadOlder(id)
    } catch (e) {
      error = errorText(e)
    }
    loadingOlder = false
  }

  // search opens in the header; it searches every channel I am in for now
  let searching = $state(false)
  let query = $state('')
  let searchInput: HTMLInputElement | undefined = $state()

  async function openSearch() {
    searching = true
    await tick()
    searchInput?.focus()
  }

  function search(e: SubmitEvent) {
    e.preventDefault()
    const q = query.trim()
    if (q) navigate(`/search?q=${encodeURIComponent(q)}`)
  }
</script>

{#if rootId}
  {#key rootId}
    <Thread channelId={id} {rootId} {canWrite} channelName={title} />
  {/key}
{:else}
  <DropZone
    label={title}
    target={title}
    onfiles={canWrite ? (files) => composer?.addFiles(files) : undefined}
  >
    <header
      class="relative flex items-center gap-2.5 border-b border-line bg-panel py-3.5 pr-4 pl-6 max-md:pl-3"
    >
      <a
        href="/"
        class="btn-icon md:hidden"
        aria-label="All conversations"
        title="All conversations"><Icon name="back" /></a
      >
      {#if ch?.kind === 'dm' && others.length === 1}
        <Avatar userId={others[0]} presence={!budgie} />
      {:else}
        <span
          aria-hidden="true"
          class="flex size-10 shrink-0 items-center justify-center rounded-[14px] bg-accent text-white"
        >
          {#if ch?.kind === 'dm'}
            <span class="text-sm font-bold">{others.length || 1}</span>
          {:else}
            <Icon name={ch?.kind === 'private' ? 'lock' : 'hash'} size={22} />
          {/if}
        </span>
      {/if}
      <div class="flex min-w-0 flex-col pl-1">
        <h1 class="truncate text-[22px] leading-tight font-bold tracking-tight">{name}</h1>
        <span class="flex items-center gap-1.5 text-xs text-meta">
          {#if quietLine}<Icon name={DND_ICON_ON} size={12} class="text-new-ink" />{/if}
          <span class="truncate">{subtitle}</span>
        </span>
      </div>

      {#if ch}
        <span class="ml-auto"></span>
        {#if canCall}
          {#if call.channel === id}
            <span
              class="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full bg-ok-bg px-3 text-[13px] font-bold text-ok-text max-md:hidden"
            >
              <span aria-hidden="true" class="size-2 rounded-full bg-online"></span>In this call
            </span>
          {:else if call.calls[id]}
            <span
              class="mr-1 flex items-center max-md:hidden"
              title={call.calls[id].users.map((u) => nameOf(u.id)).join(', ')}
            >
              {#each call.calls[id].users.slice(0, 3) as u, i (u.id)}
                <span class={['flex rounded-full ring-2 ring-panel', i > 0 && '-ml-1.5']}>
                  <Avatar userId={u.id} size="sm" />
                </span>
              {/each}
            </span>
            <button
              class="btn btn-primary max-md:w-10 max-md:px-0"
              aria-label="Join call"
              title="Join call"
              onclick={() => joinCall(id)}
            >
              <Icon name="telephone-fill" size={18} /><span class="max-md:hidden">Join call</span>
            </button>
          {:else}
            <button
              class="btn-icon"
              aria-label="Start call"
              title="Start call"
              onclick={() => joinCall(id)}><Icon name="telephone" /></button
            >
          {/if}
        {/if}
        {#if searching}
          <form
            role="search"
            onsubmit={search}
            class="flex h-11 min-w-0 flex-[0_1_440px] items-center gap-2 rounded-[14px] border-[1.5px] border-accent bg-white pr-1 pl-3 ring-4 ring-accent/14 max-md:absolute max-md:inset-x-3 max-md:z-10"
          >
            <Icon name="search" class="text-ink-2" />
            <label class="sr-only" for="channel-search">Search messages</label>
            <input
              id="channel-search"
              bind:this={searchInput}
              bind:value={query}
              type="search"
              placeholder="Search messages"
              class="h-9 min-w-0 flex-1 border-0 bg-transparent text-base text-ink md:text-sm placeholder:text-meta focus:outline-none focus-visible:outline-none [&::-webkit-search-cancel-button]:appearance-none"
              onkeydown={(e) => e.key === 'Escape' && (searching = false)}
            />
            <button
              type="button"
              class="btn-ghost text-ink-2"
              aria-label="Close search"
              title="Close search"
              onclick={() => (searching = false)}><Icon name="x" /></button
            >
          </form>
        {:else}
          <button
            class={['btn-icon', callButton && 'max-md:hidden']}
            aria-label="Search messages"
            title="Search"
            onclick={openSearch}><Icon name="search" /></button
          >
        {/if}
        <a
          class={['btn-icon', callButton && 'max-md:hidden']}
          href="/c/{id}/settings"
          aria-label="Channel settings"
          title="Channel settings"><Icon name="sliders" /></a
        >
        {#if callButton}
          <HeaderMenu class="md:hidden" settings="/c/{id}/settings" onsearch={openSearch} />
        {/if}
      {:else if outside}
        <button class="btn btn-primary ml-auto" onclick={join}>Join channel</button>
      {/if}
    </header>

    <div class="flex min-h-0 flex-1 max-md:flex-col">
      {#if watching}<CallScreen />{/if}
      <div
        class={[
          '@container flex min-h-0 min-w-0 flex-col',
          watching
            ? 'w-[400px] shrink-0 border-l border-line max-md:w-full max-md:flex-1 max-md:border-l-0'
            : 'flex-1',
        ]}
      >
        {#if error && !list.length}
          <PageProblem text={error} onretry={open} />
        {:else if error}
          <Problem class="mx-6 mt-4" text={error} />
        {/if}

        <div class={['relative flex min-h-0 flex-1 flex-col', error && !list.length && 'hidden']}>
          <!-- column-reverse keeps the view at the bottom and still when older messages load -->
          <div
            bind:this={scroller}
            class="flex flex-1 flex-col-reverse overflow-y-auto overscroll-y-contain"
            onscroll={onScroll}
          >
            <div
              class="mx-auto flex w-full max-w-[820px] flex-col gap-1.5 px-6 pt-5 pb-2 max-md:px-3 @max-[480px]:px-3"
            >
              {#if page?.hasMore}
                <button class="btn self-center" disabled={loadingOlder} onclick={older}
                  >Load older messages</button
                >
              {:else if page && !page.list.length && !unsent.length}
                <p class="py-6 text-center text-ink-2">No messages yet. Say hello.</p>
              {/if}
              {#each list as r (r.key)}
                {#if r.kind === 'day'}
                  <!-- sticks under the header while its day scrolls by -->
                  <div
                    data-day
                    class="sticky top-2 z-[5] self-center rounded-full bg-desk px-3.5 py-1.5 text-xs font-bold text-ink-2 data-stuck:shadow-[0_2px_8px_rgba(24,32,27,0.1)]"
                  >
                    {dayLabel(r.at)}
                  </div>
                {:else if r.kind === 'encrypted'}
                  <div
                    class="flex items-center gap-2.5 py-1 text-xs font-semibold text-ink-2"
                    role="separator"
                  >
                    <span class="h-px flex-1 bg-line"></span>
                    <Icon name="lock" size={14} />This conversation is encrypted from here on
                    <span class="h-px flex-1 bg-line"></span>
                  </div>
                {:else if r.kind === 'plain'}
                  <div
                    class="flex items-center gap-2.5 py-1 text-xs font-semibold text-ink-2"
                    role="separator"
                  >
                    <span class="h-px flex-1 bg-line"></span>
                    <Icon name="unlock" size={14} class="shrink-0" /><span
                      class="max-w-[440px] text-center"
                      >Not encrypted from here on. Server admins and anyone with database access can
                      read or change these messages.</span
                    >
                    <span class="h-px flex-1 bg-line"></span>
                  </div>
                {:else if r.kind === 'call'}
                  <CallLine m={r.m} last={r.last} {canCall} />
                {:else if r.kind === 'new'}
                  <div
                    bind:this={newLine}
                    class="flex items-center gap-2.5 py-1"
                    role="separator"
                    aria-label="New messages"
                  >
                    <span class="chip bg-new-bg text-new-ink">New</span>
                    <span class="h-0.5 flex-1 bg-new"></span>
                  </div>
                {:else if r.kind === 'msg'}
                  <Message m={r.m} {canWrite} short top={r.top} bottom={r.bottom} />
                {:else}
                  <PendingMessage p={r.p} top={r.top} bottom={r.bottom} />
                {/if}
              {/each}
            </div>
          </div>

          {#if newAbove && !seenNew && newCount}
            <!-- below the day label that sticks at the top -->
            <div class="pointer-events-none absolute inset-x-0 top-12 z-10 flex justify-center">
              <button
                class="pointer-events-auto inline-flex h-10 cursor-pointer items-center gap-2 rounded-full border border-edge bg-white px-4 text-[13px] font-bold shadow-[0_6px_18px_rgba(24,32,27,0.14)] hover:bg-hover"
                onclick={() => newLine?.scrollIntoView({ block: 'center', behavior: 'smooth' })}
              >
                <Icon name="up" size={18} />{newCount === 1
                  ? '1 new message'
                  : `${badge(newCount)} new messages`}
              </button>
            </div>
          {/if}
          {#if away}
            <button
              class={[
                'absolute right-5 bottom-4 z-10 inline-flex h-10 cursor-pointer items-center gap-2 rounded-full border border-edge bg-white pl-4 text-[13px] font-bold shadow-[0_6px_18px_rgba(24,32,27,0.14)] hover:bg-hover',
                cameIn ? 'pr-2' : 'pr-4',
              ]}
              onclick={() => scroller?.scrollTo({ top: 0, behavior: 'smooth' })}
            >
              <Icon name="down" size={18} />Latest
              {#if cameIn}
                <span
                  class="inline-flex h-6 items-center rounded-full bg-accent px-2 text-xs text-white"
                  >{cameIn} new</span
                >
              {/if}
            </button>
          {/if}
        </div>

        <!-- same column as the messages -->
        <div
          class="mx-auto flex w-full max-w-[820px] flex-col gap-2 px-6 max-md:px-3 @max-[480px]:px-3"
        >
          {#if e2e.asked.includes(id)}
            <p class="check-card">
              <Icon name="lock" size={18} class="text-accent" />
              <span class="flex-[1_1_260px]">
                Your older messages here were locked with your old password. When {others
                  .map(nameOf)
                  .join(' or ')} opens Budgie, read them this code on a call or face to face:
                {#await myCode() then code}<code class="font-mono font-bold">{code?.join(' ')}</code
                  >{/await}
              </span>
              <button
                class="btn h-8"
                onclick={() => closeMine(id).catch((e) => (error = errorText(e)))}
                >My messages are back</button
              >
            </p>
          {/if}
          {#if e2e.missing.includes(id) && !e2e.asked.includes(id) && others.length && active() && myKey()}
            <p class="check-card">
              <Icon name="lock" size={18} class="text-accent" />
              <span class="flex-[1_1_260px]">
                Some older messages here were locked with a password you no longer have. {others
                  .map(nameOf)
                  .join(' or ')} can give them back.
              </span>
              <button
                class="btn h-8"
                onclick={() => askAgain(id).catch((e) => (error = errorText(e)))}>Ask them</button
              >
            </p>
          {/if}
          {#each e2e.requests.filter((r) => r.channel_id === id) as r (r.user_id)}
            <KeyRequest {r} />
          {/each}
          {#each keyChanged as uid (uid)}
            <p class="alarm-card" role="alert">
              <Icon name="shield" size={18} class="text-error-text" />
              <span class="flex-[1_1_260px]">
                <strong>The security code of {app.users[uid]?.display_name} changed.</strong> They set
                a new password, or someone is in between. Compare the code in the conversation's settings.
              </span>
              <a class="btn btn-primary h-8" href="/c/{id}/settings">Compare codes</a>
              <button class="btn h-8" onclick={() => trust(uid, false)}
                >Accept without checking</button
              >
            </p>
          {/each}
          {#each keyFresh as uid (uid)}
            <p class="check-card">
              <Icon name="shield-check" size={18} class="text-accent" />
              <span class="flex-[1_1_260px]">
                This device has not seen the key of {app.users[uid]?.display_name} yet. Compare codes
                to be sure it is really them, or accept their key.
              </span>
              <a class="btn h-8" href="/c/{id}/settings">Compare codes</a>
              <button class="btn h-8" onclick={() => trust(uid, false)}>Accept</button>
            </p>
          {/each}
        </div>
        <CallPhone class="px-3 pt-2" />
        {#if canWrite}
          <Composer bind:this={composer} channelId={id} />
        {:else if ch?.archived}
          <p class="border-t border-line px-6 py-4 text-ink-2">This channel is archived.</p>
        {:else if budgie}
          <p class="border-t border-line px-6 py-4 text-ink-2">
            Budgie posts your reminders here. <a class="link" href="/reminders">See all reminders</a
            >
          </p>
        {:else if outside}
          <p class="border-t border-line px-6 py-4 text-ink-2">Join the channel to write here.</p>
        {/if}
      </div>
    </div>
  </DropZone>
{/if}
