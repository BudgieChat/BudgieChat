<script lang="ts">
  import { tick } from 'svelte'
  import { MediaQuery } from 'svelte/reactivity'
  import {
    GROUPS,
    isOneEmoji,
    loadEmoji,
    moveSpot,
    recentEmoji,
    searchEmoji,
    type Emoji,
    type EmojiGroup,
    type Spot,
  } from '../lib/emoji'
  import Icon, { type IconName } from './Icon.svelte'

  // The reaction pop-up: under the smile, a plain page on a phone. It lives on
  // body: the message list would cut it off. Focus stays in the search; the arrow
  // keys move a mark over the emoji, so typing goes on working.
  let {
    opener,
    subject,
    mine,
    onpick,
    onclose,
  }: {
    opener: HTMLElement
    subject: string // what is being reacted to, for the phone's header
    mine: string[] // emoji I already gave
    onpick: (emoji: string, byKeyboard: boolean) => void
    onclose: (back: boolean) => void // back: focus goes back to the smile
  } = $props()

  const WIDTH = 352
  const HEIGHT = 452
  const wide = new MediaQuery('(min-width: 768px)')
  const mac = /Mac/.test(navigator.platform)

  let groups = $state<EmojiGroup[]>([])
  let query = $state('')
  let spot = $state<Spot | null>(null)
  let hovered = $state<Emoji | null>(null)
  let tab = $state(0)
  let root = $state<HTMLElement>()
  let list = $state<HTMLElement>()
  let search = $state<HTMLInputElement>()
  let place = $state('')

  loadEmoji().then((g) => (groups = g))

  const named = $derived(new Map(groups.flatMap((g) => g.list.map((e) => [e.unicode, e] as const))))
  const recent = $derived(
    recentEmoji().map((u) => named.get(u) ?? { unicode: u, label: '', words: [] }),
  )
  const found = $derived(searchEmoji(groups, query))
  const searching = $derived(query.trim() !== '')
  const shown = $derived<{ name: string; list: Emoji[] }[]>(
    searching
      ? [{ name: `Results for “${query.trim()}”`, list: found }]
      : [{ name: 'Recent', list: recent }, ...groups],
  )
  const TABS: [string, IconName][] = [
    ['Recent', 'recent'],
    ...GROUPS.map(([n, i]): [string, IconName] => [n, i]),
  ]
  const marked = $derived(spot ? shown[spot[0]]?.list[spot[1]] : null)
  const about = $derived(hovered ?? marked)

  function position() {
    if (!wide.current) return (place = '')
    const box = opener.parentElement!.getBoundingClientRect()
    const below = innerHeight - box.bottom - 12
    const above = box.top - 12
    const up = below < HEIGHT && above > below
    const height = Math.min(HEIGHT, up ? above : below)
    const left = Math.max(8, Math.min(box.right - WIDTH, innerWidth - WIDTH - 8))
    const top = up ? box.top - 4 - height : box.bottom + 4
    place = `left:${left}px;top:${top}px;height:${height}px`
  }

  // a phone keeps its keyboard closed until the search is tapped, so the emoji stay in sight
  $effect(() => {
    if (wide.current) search?.focus()
  })

  // the list under it can scroll while it is open
  $effect(() => {
    position()
    addEventListener('resize', position)
    addEventListener('scroll', position, true)
    return () => {
      removeEventListener('resize', position)
      removeEventListener('scroll', position, true)
    }
  })

  $effect(() => {
    const outside = (e: PointerEvent) => {
      const t = e.target as Node
      if (!root?.contains(t) && !opener.contains(t)) onclose(false)
    }
    document.addEventListener('pointerdown', outside)
    return () => document.removeEventListener('pointerdown', outside)
  })

  function onSearch() {
    if (isOneEmoji(query)) return onpick(query.trim(), true)
    hovered = null
    spot = searching && found.length ? [0, 0] : null
    if (list) list.scrollTop = 0
  }

  async function onKey(e: KeyboardEvent) {
    if (e.isComposing) return
    if (e.key === 'Escape') {
      e.stopPropagation()
      return onclose(true)
    }
    if (e.key === 'Enter' && marked) {
      e.preventDefault()
      return onpick(marked.unicode, true)
    }
    if (!e.key.startsWith('Arrow')) return
    e.preventDefault()
    const cols = wide.current ? 8 : 6
    spot = moveSpot(
      shown.map((g) => g.list.length),
      spot,
      e.key,
      cols,
    )
    hovered = null
    await tick()
    list?.querySelector('[data-marked]')?.scrollIntoView({ block: 'nearest' })
  }

  // one listener for all the emoji: there are near 1900
  function emojiAt(e: Event): Emoji | null {
    const b = (e.target as HTMLElement).closest<HTMLElement>('[data-at]')
    if (!b) return null
    const [g, i] = b.dataset.at!.split(':').map(Number)
    return shown[g]?.list[i] ?? null
  }

  function jump(i: number) {
    const sec = list?.querySelector<HTMLElement>(`[data-section="${i}"]`)
    if (list && sec) list.scrollTop = sec.offsetTop
    tab = i
  }

  function onScroll() {
    if (searching || !list) return
    const secs = list.querySelectorAll<HTMLElement>('[data-section]')
    let at = 0
    for (const [i, s] of secs.entries()) if (s.offsetTop <= list.scrollTop + 8) at = i
    tab = at
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  bind:this={root}
  role="dialog"
  tabindex="-1"
  aria-label="Add a reaction"
  style={place}
  class="fixed z-40 flex flex-col overflow-hidden bg-panel max-md:inset-x-0 max-md:top-[var(--seen-top,0px)] max-md:h-[var(--seen-height,100dvh)] md:w-[352px] md:rounded-2xl md:border md:border-edge md:bg-white md:shadow-[0_14px_32px_rgba(24,32,27,0.16)]"
  onkeydown={onKey}
  {@attach (el) => {
    document.body.append(el)
    return () => el.remove()
  }}
>
  <header class="flex items-center gap-3 border-b border-line py-3.5 pr-4 pl-3 md:hidden">
    <button class="btn-icon" aria-label="Back" title="Back" onclick={() => onclose(false)}
      ><Icon name="back" /></button
    >
    <div class="flex min-w-0 flex-col">
      <h1 class="text-[22px] leading-tight font-bold tracking-tight">Add a reaction</h1>
      <span class="truncate text-xs text-meta">{subject}</span>
    </div>
  </header>

  <div class="flex flex-col gap-2 px-2.5 pt-2.5 pb-1.5 max-md:px-3 max-md:pt-3">
    <div class="relative flex items-center">
      <Icon name="search" size={16} class="pointer-events-none absolute left-3 text-meta" />
      <input
        class="input pl-9"
        placeholder="Search emoji"
        aria-label="Search emoji"
        autocomplete="off"
        autocapitalize="off"
        spellcheck="false"
        bind:this={search}
        bind:value={query}
        oninput={onSearch}
      />
    </div>
    {#if !searching}
      <div class="flex" role="group" aria-label="Emoji groups">
        {#each TABS as [name, icon], i (name)}
          <button
            class={[
              'flex h-9 flex-1 cursor-pointer items-center justify-center rounded-[10px] max-md:h-11',
              tab === i ? 'bg-hover text-ink' : 'text-meta hover:bg-hover',
            ]}
            aria-label={name}
            title={name}
            aria-pressed={tab === i}
            onclick={() => jump(i)}><Icon name={icon} size={18} /></button
          >
        {/each}
      </div>
    {/if}
  </div>

  <div
    bind:this={list}
    class="relative min-h-0 flex-1 overflow-x-hidden overflow-y-auto px-1 pb-2"
    onscroll={onScroll}
    onpointerover={(e) => (hovered = emojiAt(e))}
    onpointerleave={() => (hovered = null)}
    onclick={(e) => {
      const emoji = emojiAt(e)
      if (emoji) onpick(emoji.unicode, false)
    }}
    role="presentation"
  >
    {#if searching && groups.length && !found.length}
      <p class="py-6 text-center text-sm text-ink-2">Nothing found for “{query.trim()}”.</p>
    {:else}
      {#each shown as g, gi (g.name)}
        <section data-section={gi} class="mx-auto w-fit">
          <h2 class="px-0.5 pt-2 pb-1 text-xs font-bold text-meta">{g.name}</h2>
          <div class="grid grid-cols-[repeat(6,56px)] md:grid-cols-[repeat(8,40px)]">
            {#each g.list as e, i (e.unicode)}
              {@const own = mine.includes(e.unicode)}
              {@const on = spot?.[0] === gi && spot[1] === i}
              <button
                tabindex="-1"
                data-at="{gi}:{i}"
                data-marked={on || undefined}
                aria-label="React with {e.label || e.unicode}"
                aria-pressed={own}
                class={[
                  'flex size-14 cursor-pointer items-center justify-center rounded-[10px] text-[26px] leading-none hover:bg-hover md:size-10 md:text-[22px]',
                  own && 'bg-accent/12 ring-[1.5px] ring-accent ring-inset',
                  on && 'outline-[3px] -outline-offset-1 outline-accent',
                ]}>{e.unicode}</button
              >
            {/each}
          </div>
        </section>
      {/each}
    {/if}
  </div>

  {#if !searching || found.length}
    <div class="flex min-h-11 items-center gap-2 border-t border-line px-3 max-md:hidden">
      {#if about}
        <span class="text-[22px] leading-none">{about.unicode}</span>
        <span class="truncate text-[13px] font-semibold">{about.label}</span>
      {:else if mac}
        <span class="flex items-center gap-1.5 truncate text-xs text-meta">
          <kbd class="key">⌃</kbd><kbd class="key">⌘</kbd><kbd class="key">Space</kbd>
          works here too
        </span>
      {:else}
        <span class="truncate text-xs text-meta">Pick an emoji</span>
      {/if}
    </div>
  {/if}
</div>

<style>
  .key {
    display: inline-flex;
    align-items: center;
    height: 22px;
    padding: 0 6px;
    border-radius: 6px;
    border: 1px solid var(--color-edge);
    background: #fff;
    font: inherit;
    font-weight: 600;
    color: var(--color-ink);
  }
</style>
