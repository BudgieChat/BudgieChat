<script lang="ts">
  import type { Snippet } from 'svelte'
  import Icon from './Icon.svelte'

  // The top of a page on the stage: a back button, the title and optional controls.
  let {
    title,
    sub = '',
    back = '/',
    backLabel = 'Back to messages',
    children,
  }: {
    title: string
    sub?: string
    back?: string
    backLabel?: string
    children?: Snippet
  } = $props()
</script>

<header class="flex items-center gap-3.5 border-b border-line bg-panel py-3.5 pr-6 pl-4">
  <a class="btn-icon" href={back} aria-label={backLabel} title={backLabel}><Icon name="back" /></a>
  <div class="flex min-w-0 flex-col">
    <h1 class="truncate text-[22px] leading-tight font-bold tracking-tight">{title}</h1>
    {#if sub}<span class="text-xs text-meta">{sub}</span>{/if}
  </div>
  {@render children?.()}
</header>
