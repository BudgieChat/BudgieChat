<script lang="ts">
  import { api, errorText, fileURL, type Message, type MessageInfo } from '../lib/api'
  import { ask } from '../lib/confirm.svelte'
  import { rememberEmoji } from '../lib/emoji'
  import { reporting } from '../lib/report.svelte'
  import {
    clock,
    formatSize,
    formatTime,
    shortClock,
    fromLocalInput,
    presets,
    parse,
    decodeMentions,
    encodeMentions,
    mentionLabel,
    mentionsMe,
    plainText,
    INLINE_IMAGES,
    canDelete as coreCanDelete,
  } from '@budgiechat/core'
  import { client, s } from '../lib/client.svelte'
  import { channelPath } from '../lib/route'
  import { navigate } from '../lib/router.svelte'
  import { app, deleteMessage, editMessage, nameOf, toggleReaction } from '../lib/state.svelte'
  import { editable, isDm, plainOf } from '../lib/e2e.svelte'
  import Avatar from './Avatar.svelte'
  import EmojiPicker from './EmojiPicker.svelte'
  import Icon from './Icon.svelte'
  import Problem from './Problem.svelte'
  import Rendered from './Rendered.svelte'
  import SealedFile from './SealedFile.svelte'

  // root: the big first message of a thread. short: the day is shown above it.
  // top / bottom: the message shares a card with the one above / below it.
  let {
    m,
    canWrite,
    inThread = false,
    root = false,
    short = false,
    top = false,
    bottom = false,
  }: {
    m: Message
    canWrite: boolean
    inThread?: boolean
    root?: boolean
    short?: boolean
    top?: boolean
    bottom?: boolean
  } = $props()

  const SHUT: Record<string, string> = {
    pending: 'Decrypting…',
    nokey: 'Encrypted message. Enter your password at the top to read it.',
    http: 'DMs are end-to-end encrypted and do not work over http.',
    old_format: "Old message format. Can't open it.",
    unverified: "Can't confirm who sent this.",
    failed: "Can't open this message on this device.",
  }

  const FAST = [
    ['👍', 'thumbs up'],
    ['👀', 'eyes'],
    ['❤️', 'heart'],
  ]

  const user = $derived(app.users[m.user_id])
  const mine = $derived(m.user_id === app.me?.id)
  // a dm's message decrypts here; its files are the ones inside it
  const plain = $derived(plainOf(m))
  // a row that did not open shows nothing of itself: no text, files, reactions or menu
  const opened = $derived(typeof plain === 'object')
  const text = $derived(typeof plain === 'object' ? plain.body : '')
  const sealedFiles = $derived(typeof plain === 'object' ? (plain.files ?? []) : [])
  const tree = $derived(parse(text))
  const forMe = $derived(!mine && !m.deleted && mentionsMe(tree, app.me!.id))
  const grouped = $derived(top || bottom)
  // a dm's server files are only blobs; sealedFiles has them
  const plainFiles = $derived(m.e2e || isDm(m.channel_id) ? [] : m.files)
  const images = $derived(plainFiles.filter((f) => INLINE_IMAGES.includes(f.mime)))
  const others = $derived(plainFiles.filter((f) => !INLINE_IMAGES.includes(f.mime)))
  const canEdit = $derived(editable(m, canWrite))
  const canDelete = $derived(coreCanDelete(s(), m))
  const canReport = $derived(!mine && !!app.me?.privacy && !!user && !user.bot && !user.deleted)
  const canReact = $derived((s(), client.state.canReact(m)))
  let editing = $state(false)
  let draft = $state('')
  let reacting = $state(false)
  let error = $state('')
  let menuOpen = $state(false)
  let menuView = $state<'main' | 'remind'>('main') // Remind me opens its times in the same menu
  let reminding = $state(false)
  let remindAt = $state('') // the datetime-local value
  let notice = $state('')
  let menuUp = $state(false) // near the bottom of the list it opens upward
  let toolbar: HTMLDivElement | undefined = $state()
  let moreButton: HTMLButtonElement | undefined = $state()
  let smile: HTMLButtonElement | undefined = $state()

  const reacted = (emoji: string) =>
    m.reactions.some((r) => r.emoji === emoji && r.user_ids.includes(app.me?.id ?? ''))

  function startEdit() {
    menuOpen = false
    draft = decodeMentions(text, (id) => mentionLabel(app.users[id]))
    editing = true
  }

  async function saveEdit() {
    // everyone, so a mention of someone deactivated since stays a mention
    const body = encodeMentions(draft.trim(), Object.values(app.users))
    if (!body && !m.files.length) return
    try {
      await editMessage(m, body)
      editing = false
      error = ''
    } catch (e) {
      error = errorText(e)
    }
  }

  function onEditKey(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault()
      saveEdit()
    } else if (e.key === 'Escape') {
      editing = false
    }
  }

  async function remove() {
    menuOpen = false
    const sure = await ask(
      'Delete this message?',
      'Everyone sees “This message was deleted.” in its place. You cannot undo this.',
      'Delete',
    )
    if (!sure) return
    try {
      await deleteMessage(m)
    } catch (e) {
      error = errorText(e)
    }
  }

  // the server has no text of an encrypted message, so what is on screen goes with the report
  function report() {
    menuOpen = false
    reporting.current = {
      user_id: m.user_id,
      message_id: m.id,
      sealed: m.e2e ? text : undefined,
    }
  }

  // the times list is taller than the menu; near the bottom it opens upward
  function placeMenu(height: number) {
    if (!toolbar) return
    const list = toolbar.closest('.overflow-y-auto') ?? document.documentElement
    menuUp = toolbar.getBoundingClientRect().bottom + height > list.getBoundingClientRect().bottom
  }

  function showTimes() {
    notice = ''
    placeMenu(360)
    menuView = 'remind'
  }

  // a date and time of my own: the field opens under the message
  function pickTime() {
    menuOpen = false
    reminding = true
  }

  // focus goes back where it came from, as when the menu closes with Escape
  function closeRemind() {
    reminding = false
    moreButton?.focus()
  }

  async function remind(at: Date | null) {
    menuOpen = false
    if (!at) {
      error = 'Pick a date and time.'
      return
    }
    try {
      await api('POST', '/reminders', { message_id: m.id, remind_at: at.toISOString() })
      closeRemind()
      remindAt = ''
      error = ''
      notice = `Reminder set for ${formatTime(at.toISOString())}.`
    } catch (e) {
      error = errorText(e)
    }
  }

  // a budgie reminder opens the message it is about
  async function openRef() {
    try {
      const { message } = await api<MessageInfo>('GET', `/messages/${m.ref_id}`)
      navigate(channelPath(message.channel_id, message.parent_id))
    } catch (e) {
      error = errorText(e)
    }
  }

  async function react(emoji: string) {
    reacting = false
    if (!reacted(emoji)) rememberEmoji(emoji)
    try {
      await toggleReaction(m, emoji)
      error = ''
    } catch (e) {
      error = errorText(e)
    }
  }

  // the menu closes on a click outside the toolbar
  $effect(() => {
    if (!menuOpen) return
    const outside = (e: PointerEvent) => {
      if (!toolbar?.contains(e.target as Node)) menuOpen = false
    }
    document.addEventListener('pointerdown', outside)
    return () => document.removeEventListener('pointerdown', outside)
  })

  function toggleMenu() {
    reacting = false
    if (!menuOpen) {
      placeMenu(160)
      menuView = 'main'
    }
    menuOpen = !menuOpen
  }

  function onMenuKey(e: KeyboardEvent) {
    const items = [
      ...(e.currentTarget as HTMLElement).querySelectorAll<HTMLElement>('[role=menuitem]'),
    ]
    const i = items.indexOf(document.activeElement as HTMLElement)
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      const step = e.key === 'ArrowDown' ? 1 : items.length - 1
      items[(i + step) % items.length]?.focus()
    } else if (e.key === 'Escape') {
      menuOpen = false
      moreButton?.focus()
    } else if (e.key === 'Tab') {
      menuOpen = false
    }
  }
</script>

{#snippet edited()}<span class="text-xs text-meta">(edited)</span>{/snippet}

{#if plain === 'hidden'}
  <!-- not from a member of this dm: it shows nothing -->
{:else if plain === 'system'}
  <!-- a reminder or call row in a dm: fixed text, never its body or a person's name -->
  <p class="flex items-center gap-2.5 py-1 text-xs font-semibold text-ink-2">
    <Icon name="alarm" size={14} />Budgie · {m.call ? 'Call' : 'Reminder'}
    {#if m.ref_id && !m.deleted}
      <button class="link cursor-pointer" onclick={openRef}>View message</button>
    {/if}
  </p>
{:else}
  <!-- a click leaves focus in the toolbar, which keeps it shown; leaving with the
     mouse lets it go. Keyboard focus never gets a mouseleave. -->
  <article
    tabindex="-1"
    onmouseleave={(e) => {
      const f = document.activeElement
      if (
        !menuOpen &&
        !reacting &&
        !reminding &&
        !editing &&
        f instanceof HTMLElement &&
        e.currentTarget.contains(f)
      )
        f.blur()
    }}
    class={[
      'group relative flex gap-3 px-3.5',
      top ? '-mt-1.5 pt-0.5' : 'rounded-t-[18px] pt-2.5',
      bottom ? 'pb-0.5' : 'rounded-b-[18px] pb-2.5',
      root
        ? 'border-[1.5px] border-accent/30'
        : [
            'border-x',
            !top && 'border-t',
            !bottom && 'border-b',
            forMe && !grouped ? 'border-mention-line' : 'border-line',
          ],
      forMe
        ? 'bg-mention-bg'
        : grouped
          ? 'bg-white focus-within:bg-stage hover:bg-stage'
          : 'bg-white',
    ]}
  >
    {#if top}
      <!-- the photo column shows the time on hover -->
      <time
        class="w-8 shrink-0 text-center text-xs leading-[21px] whitespace-nowrap text-meta opacity-0 group-focus-within:opacity-100 group-hover:opacity-100"
        datetime={m.created_at}
        title={formatTime(m.created_at)}>{shortClock(m.created_at)}</time
      >
    {:else}
      <Avatar userId={m.user_id} />
    {/if}
    <div class="flex min-w-0 flex-1 flex-col gap-0.5">
      {#if !top}
        <header class="flex flex-wrap items-baseline gap-x-2.5">
          <span class="max-w-full truncate text-sm font-bold"
            >{user?.display_name ?? 'Unknown'}</span
          >
          {#if user?.deactivated && !user.deleted}<span class="text-xs text-meta"
              >(deactivated)</span
            >{/if}
          <time class="text-xs text-meta" datetime={m.created_at} title={formatTime(m.created_at)}
            >{short ? clock(m.created_at) : formatTime(m.created_at)}</time
          >
          {#if m.edited_at && !m.deleted}{@render edited()}{/if}
        </header>
      {/if}

      {#if m.deleted}
        <p class="leading-normal text-ink-2 italic">This message was deleted.</p>
      {:else if editing}
        <label class="sr-only" for="edit-{m.id}">Edit the message</label>
        <textarea
          id="edit-{m.id}"
          class="input mt-1 resize-y"
          rows="3"
          bind:value={draft}
          onkeydown={onEditKey}
          {@attach (el) => el.focus()}></textarea>
        <div class="mt-2 flex gap-2">
          <button class="btn btn-primary" onclick={saveEdit}>Save</button>
          <button class="btn" onclick={() => (editing = false)}>Cancel</button>
        </div>
      {:else if typeof plain === 'string'}
        <p class="flex items-center gap-1.5 leading-normal text-ink-2 italic">
          <Icon name="lock" size={14} />
          {SHUT[plain]}
        </p>
      {:else}
        <div class={root ? 'text-[15px]' : ''}>
          <Rendered blocks={tree} tail={top && m.edited_at ? edited : undefined} />
        </div>
        {#if plain.old}
          <p class="flex items-center gap-1.5 text-xs text-meta">
            <Icon name="shield" size={12} />Signed with an old key
          </p>
        {/if}
      {/if}
      {#if !m.deleted}
        {#each sealedFiles as f (f.id)}<SealedFile {f} />{/each}
      {/if}

      {#if !m.deleted && images.length === 1}
        <a class="mt-2 self-start" href={fileURL(images[0].id)} target="_blank" rel="noopener">
          <img
            src={fileURL(images[0].id)}
            alt={images[0].name}
            loading="lazy"
            class="max-h-72 max-w-full rounded-xl border border-line"
          />
        </a>
      {:else if !m.deleted && images.length > 1}
        <!-- photos in one row, each at its own width; the row scrolls sideways -->
        <div class="mt-2 flex snap-x snap-mandatory gap-2 overflow-x-auto pb-1.5">
          {#each images as f (f.id)}
            <a class="shrink-0 snap-start" href={fileURL(f.id)} target="_blank" rel="noopener">
              <img
                src={fileURL(f.id)}
                alt={f.name}
                loading="lazy"
                class="h-[200px] w-auto max-w-none rounded-xl border border-line"
              />
            </a>
          {/each}
        </div>
      {/if}
      {#if !m.deleted && others.length}
        <div class="mt-2 flex flex-wrap items-start gap-2">
          {#each others as f (f.id)}
            <a
              href={fileURL(f.id)}
              download={f.name}
              class="flex h-14 w-[340px] max-w-full items-center gap-3 rounded-[14px] border border-edge bg-white px-3.5 text-ink hover:bg-hover"
            >
              <span class="flex size-9 items-center justify-center rounded-[10px] bg-hover">
                <Icon name="file" />
              </span>
              <span class="flex min-w-0 flex-1 flex-col">
                <span class="truncate text-[13px] font-semibold">{f.name}</span>
                <span class="text-xs text-meta">{formatSize(f.size)}</span>
              </span>
              <Icon name="download" class="text-ink-2" />
            </a>
          {/each}
        </div>
      {/if}

      {#if opened && m.reactions.length}
        <div class="flex flex-wrap gap-2 pt-1">
          {#each m.reactions as r (r.emoji)}
            {@const own = r.user_ids.includes(app.me?.id ?? '')}
            <button
              class={[
                'inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-full border px-3.5 text-[13px] disabled:cursor-default',
                own
                  ? 'border-[1.5px] border-accent bg-accent/12 font-bold'
                  : 'border-edge bg-stage font-semibold hover:bg-hover',
              ]}
              title={r.user_ids.map(nameOf).join(', ')}
              aria-pressed={own}
              disabled={!canReact}
              onclick={() => react(r.emoji)}
            >
              <span class="text-[15px]">{r.emoji}</span>{r.user_ids.length}
            </button>
          {/each}
        </div>
      {/if}

      {#if !inThread && m.reply_count > 0}
        <div class="pt-1">
          <a
            class="-ml-2.5 inline-flex h-8 items-center gap-1.5 rounded-[10px] px-2.5 text-[13px] font-bold text-accent hover:bg-hover"
            href={channelPath(m.channel_id, m.id)}
          >
            <Icon name="reply" size={16} />
            {m.reply_count === 1 ? '1 reply' : `${m.reply_count} replies`}
            {#if m.last_reply_at}
              <span class="text-xs font-normal text-meta"
                >· last reply {formatTime(m.last_reply_at)}</span
              >
            {/if}
          </a>
        </div>
      {/if}

      {#if m.ref_id && !m.deleted}
        <div class="pt-1">
          <button
            class="-ml-2.5 inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-[10px] px-2.5 text-[13px] font-bold text-accent hover:bg-hover"
            onclick={openRef}><Icon name="alarm" size={16} />View message</button
          >
        </div>
      {/if}

      {#if reminding}
        <form
          class="mt-2 flex flex-wrap items-center gap-2"
          onsubmit={(e) => {
            e.preventDefault()
            remind(fromLocalInput(remindAt))
          }}
        >
          <label class="sr-only" for="remind-{m.id}">Date and time</label>
          <input
            id="remind-{m.id}"
            type="datetime-local"
            class="input w-auto"
            bind:value={remindAt}
            onkeydown={(e) => e.key === 'Escape' && closeRemind()}
            {@attach (el) => el.focus()}
          />
          <button
            class="btn btn-primary size-11 px-0"
            aria-label="Set reminder"
            title="Set reminder"
            disabled={!remindAt}><Icon name="check" /></button
          >
          <button
            type="button"
            class="btn-icon size-11"
            aria-label="Cancel"
            title="Cancel"
            onclick={closeRemind}><Icon name="x" size={18} /></button
          >
        </form>
      {/if}
      {#if notice}<Problem class="mt-2" text={notice} done />{/if}

      {#if error}<Problem class="mt-2" text={error} />{/if}
    </div>

    {#if opened && !m.deleted && !editing}
      <!-- shown on hover and focus; a tap focuses the message on touch screens. It stays
         in the tab order, so Tab reaches it. -->
      <div
        bind:this={toolbar}
        role="toolbar"
        aria-label="Message actions"
        class={[
          'absolute -top-5 right-3.5 z-10 flex items-center gap-0.5 rounded-[14px] border border-edge bg-white p-1 shadow-[0_6px_18px_rgba(24,32,27,0.12)]',
          menuOpen || reacting
            ? 'opacity-100'
            : 'pointer-events-none opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100',
        ]}
      >
        {#if canReact}
          {#each FAST as [emoji, label] (emoji)}
            {@const own = reacted(emoji)}
            <button
              class={[
                'btn-ghost text-base',
                own && 'bg-accent/12 ring-[1.5px] ring-accent ring-inset',
              ]}
              aria-label="React with {label}"
              aria-pressed={own}
              title={label[0].toUpperCase() + label.slice(1)}
              onclick={() => react(emoji)}>{emoji}</button
            >
          {/each}
          <span aria-hidden="true" class="mx-1 h-6 w-px bg-line"></span>
        {/if}
        {#if !inThread && m.parent_id === null}
          <a
            class="btn-ghost"
            href={channelPath(m.channel_id, m.id)}
            aria-label="Reply in thread"
            title="Reply in thread"><Icon name="reply" /></a
          >
        {/if}
        {#if canReact}
          <button
            bind:this={smile}
            class={['btn-ghost', reacting && 'bg-hover']}
            aria-label="More reactions"
            title="More reactions"
            aria-haspopup="dialog"
            aria-expanded={reacting}
            onclick={() => {
              menuOpen = false
              reacting = !reacting
            }}><Icon name="smile" /></button
          >
        {/if}
        <button
          bind:this={moreButton}
          class={['btn-ghost', menuOpen && 'bg-hover']}
          aria-label="More actions"
          title="More actions"
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          onclick={toggleMenu}><Icon name="more" /></button
        >

        {#if menuOpen}
          <div
            role="menu"
            tabindex="-1"
            aria-label="More actions"
            class={[
              'absolute right-0 flex w-[220px] flex-col gap-0.5 rounded-[14px] border border-edge bg-white p-1.5 shadow-[0_14px_32px_rgba(24,32,27,0.16)]',
              menuUp ? 'bottom-full mb-1' : 'top-full mt-1',
            ]}
            onkeydown={onMenuKey}
          >
            {#if menuView === 'remind'}
              <span class="px-3 pt-1.5 pb-1 text-xs font-bold text-meta">Remind me</span>
              {#each presets() as p, i (p.label)}
                <!-- the time is worked out on the click, not when the menu opened -->
                <button
                  role="menuitem"
                  class="flex h-10 w-full cursor-pointer items-center gap-3 rounded-[10px] px-3 text-left font-semibold hover:bg-hover"
                  {@attach (el) => {
                    if (i === 0) el.focus()
                  }}
                  onclick={() => remind(presets()[i].at)}
                  ><Icon name="alarm" size={18} />{p.label}</button
                >
              {/each}
              <span aria-hidden="true" class="mx-1.5 my-1 h-px bg-line"></span>
              <button
                role="menuitem"
                class="flex h-10 w-full cursor-pointer items-center gap-3 rounded-[10px] px-3 text-left font-semibold hover:bg-hover"
                onclick={pickTime}><Icon name="calendar" size={18} />Pick a date and time…</button
              >
            {:else}
              <button
                role="menuitem"
                class="flex h-10 w-full cursor-pointer items-center gap-3 rounded-[10px] px-3 text-left font-semibold hover:bg-hover"
                {@attach (el) => el.focus()}
                onclick={showTimes}><Icon name="alarm" size={18} />Remind me</button
              >
              {#if canEdit}
                <button
                  role="menuitem"
                  class="flex h-10 w-full cursor-pointer items-center gap-3 rounded-[10px] px-3 text-left font-semibold hover:bg-hover"
                  onclick={startEdit}><Icon name="edit" size={18} />Edit</button
                >
              {/if}
              {#if canReport}
                <button
                  role="menuitem"
                  class="flex h-10 w-full cursor-pointer items-center gap-3 rounded-[10px] px-3 text-left font-semibold hover:bg-hover"
                  onclick={report}><Icon name="flag" size={18} />Report</button
                >
              {/if}
              {#if canDelete}
                <button
                  role="menuitem"
                  class="flex h-10 w-full cursor-pointer items-center gap-3 rounded-[10px] px-3 text-left font-semibold text-error-text hover:bg-error-bg"
                  onclick={remove}><Icon name="trash" size={18} />Delete</button
                >
              {/if}
            {/if}
          </div>
        {/if}
      </div>
      {#if reacting && smile}
        <EmojiPicker
          opener={smile}
          subject="{user?.display_name ?? 'Unknown'}: {plainText(tree, nameOf)}"
          mine={m.reactions
            .filter((r) => r.user_ids.includes(app.me?.id ?? ''))
            .map((r) => r.emoji)}
          onpick={(emoji, byKeyboard) => {
            react(emoji)
            if (byKeyboard) smile?.focus()
          }}
          onclose={(back) => {
            reacting = false
            if (back) smile?.focus()
          }}
        />
      {/if}
    {/if}
  </article>
{/if}
