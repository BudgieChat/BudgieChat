<script lang="ts">
  import Icon from './Icon.svelte'

  // On a phone the call button leaves no room for three buttons, so search and
  // settings sit behind this one.
  let {
    settings,
    onsearch,
    class: cls = '',
  }: { settings: string; onsearch: () => void; class?: string } = $props()

  let open = $state(false)
  let root: HTMLElement | undefined = $state()
  let button: HTMLButtonElement | undefined = $state()

  $effect(() => {
    if (!open) return
    const outside = (e: PointerEvent) => {
      if (!root?.contains(e.target as Node)) open = false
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
      open = false
      button?.focus()
    } else if (e.key === 'Tab') {
      open = false
    }
  }
</script>

<div bind:this={root} class="relative {cls}">
  <button
    bind:this={button}
    class={['btn-icon', open && 'bg-hover']}
    aria-label="More"
    title="More"
    aria-haspopup="menu"
    aria-expanded={open}
    onclick={() => (open = !open)}><Icon name="more" /></button
  >
  {#if open}
    <div
      role="menu"
      tabindex="-1"
      aria-label="More"
      class="absolute top-full right-0 z-20 mt-1 flex w-[220px] flex-col gap-0.5 rounded-[14px] border border-edge bg-white p-1.5 shadow-[0_14px_32px_rgba(24,32,27,0.16)]"
      onkeydown={onkey}
    >
      <button
        role="menuitem"
        class="flex h-12 w-full cursor-pointer items-center gap-3 rounded-[10px] px-3 text-left text-sm font-semibold hover:bg-hover"
        {@attach (el) => el.focus()}
        onclick={() => {
          open = false
          onsearch()
        }}><Icon name="search" size={18} />Search messages</button
      >
      <a
        role="menuitem"
        href={settings}
        class="flex h-12 w-full items-center gap-3 rounded-[10px] px-3 text-sm font-semibold text-ink no-underline hover:bg-hover"
        ><Icon name="sliders" size={18} />Settings</a
      >
    </div>
  {/if}
</div>
