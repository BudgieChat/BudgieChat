<script lang="ts" module>
  // One card for the whole app; App shows it, mention chips open it.
  export const card = $state<{ current: { id: string; chip: HTMLElement } | null }>({
    current: null,
  })

  // show changes the open card; aria-expanded marks the one chip that has it
  export function show(next: { id: string; chip: HTMLElement } | null) {
    card.current?.chip.setAttribute('aria-expanded', 'false')
    next?.chip.setAttribute('aria-expanded', 'true')
    card.current = next
  }

  // toggleCard opens the card of id under the chip, or closes it when that chip has it open
  export function toggleCard(id: string, chip: HTMLElement) {
    // a drag that selected text is not a click on the chip
    if (getSelection()?.isCollapsed === false) return
    show(card.current?.chip === chip ? null : { id, chip })
  }
</script>

<script lang="ts">
  import { reporting } from '../lib/report.svelte'
  import { app } from '../lib/state.svelte'
  import Avatar from './Avatar.svelte'
  import Icon from './Icon.svelte'

  const GAP = 8 // between the chip and the card
  const EDGE = 12 // the card keeps this far from the window's sides
  const ROOM = 220 // less than this under the chip: the card opens above it

  let el = $state<HTMLDivElement>()
  let pos = $state({ top: 0, left: 0, arrow: 0, up: false })
  const user = $derived(card.current ? app.users[card.current.id] : undefined)

  function place() {
    const c = card.current
    if (!c || !el) return
    const r = c.chip.getBoundingClientRect()
    const w = el.offsetWidth
    const up = innerHeight - r.bottom < ROOM && r.top > innerHeight - r.bottom
    const mid = r.left + r.width / 2
    const left = Math.min(Math.max(mid - w / 2, EDGE), innerWidth - w - EDGE)
    pos = {
      top: up ? r.top - GAP - el.offsetHeight : r.bottom + GAP,
      left,
      arrow: Math.min(Math.max(mid - left, 18), w - 18),
      up,
    }
  }

  function close(focusChip = false) {
    const chip = card.current?.chip
    show(null)
    if (focusChip) chip?.focus()
  }

  $effect(() => {
    if (!card.current) return
    void user // a new title or photo changes the size
    place()
    const key = (e: KeyboardEvent) => e.key === 'Escape' && close(true)
    const down = (e: PointerEvent) => {
      const t = e.target as Node
      if (!el?.contains(t) && !card.current?.chip.contains(t)) close()
    }
    // ponytail: any scroll closes it, the card does not follow the chip
    const scroll = (e: Event) => !el?.contains(e.target as Node) && close()
    const resize = () => close()
    addEventListener('keydown', key)
    addEventListener('pointerdown', down, true)
    addEventListener('scroll', scroll, true)
    addEventListener('resize', resize)
    return () => {
      removeEventListener('keydown', key)
      removeEventListener('pointerdown', down, true)
      removeEventListener('scroll', scroll, true)
      removeEventListener('resize', resize)
    }
  })

  // a chip that left the page (its message was deleted, the channel changed) takes the card along
  $effect(() => {
    if (card.current && !card.current.chip.isConnected) show(null)
  })
</script>

{#if card.current && user}
  <div
    bind:this={el}
    role="dialog"
    aria-label={user.display_name}
    class="fixed z-50 flex w-[300px] flex-col items-center gap-1 rounded-[18px] border border-edge bg-white p-4 text-center shadow-[0_14px_32px_rgba(24,32,27,0.16)] max-[480px]:w-[calc(100vw-32px)]"
    style:top="{pos.top}px"
    style:left="{pos.left}px"
  >
    <span
      class={[
        'absolute size-3 rotate-45 border-edge bg-white',
        pos.up ? '-bottom-[7px] border-r border-b' : '-top-[7px] border-t border-l',
      ]}
      style:left="{pos.arrow - 6}px"
      aria-hidden="true"
    ></span>
    <div class={['mb-2', user.deactivated && 'opacity-50']}>
      <Avatar userId={user.id} size="lg" />
    </div>
    <p class="line-clamp-2 text-lg leading-6 font-bold [overflow-wrap:anywhere]">
      {user.display_name}
    </p>
    {#if user.nick}<p class="text-sm text-meta">@{user.nick}</p>{/if}
    {#if user.title}
      <p class="text-sm text-ink-2 [overflow-wrap:anywhere] [unicode-bidi:plaintext]">
        {user.title}
      </p>
    {/if}
    {#if user.deactivated && !user.deleted}<span class="mt-1 chip bg-hover text-ink-2"
        >Deactivated</span
      >{/if}
    {#if app.me?.privacy && user.id !== app.me.id && !user.bot && !user.deleted}
      <button
        class="btn mt-3"
        onclick={() => {
          const id = user.id
          close()
          reporting.current = { user_id: id }
        }}><Icon name="flag" size={18} />Report</button
      >
    {/if}
  </div>
{/if}
