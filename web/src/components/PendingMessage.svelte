<script lang="ts">
  import { parse } from '@budgiechat/core'
  import { app, discard, nameOf, retry, type Pending } from '../lib/state.svelte'
  import Avatar from './Avatar.svelte'
  import Problem from './Problem.svelte'
  import Rendered from './Rendered.svelte'

  // My message before the server has it.
  // top / bottom: it shares a card with the message above / below it.
  let { p, top = false, bottom = false }: { p: Pending; top?: boolean; bottom?: boolean } = $props()

  const me = $derived(app.me!.id)
</script>

<article
  class={[
    'flex gap-3 bg-white px-3.5',
    top ? '-mt-1.5 pt-0.5' : 'rounded-t-[18px] pt-2.5',
    bottom ? 'pb-0.5' : 'rounded-b-[18px] pb-2.5',
    p.error && !top && !bottom
      ? 'border-[1.5px] border-error'
      : ['border-x border-line', !top && 'border-t', !bottom && 'border-b'],
  ]}
>
  {#if top}
    <span class="w-8 shrink-0"></span>
  {:else}
    <Avatar userId={me} />
  {/if}
  <div class="flex min-w-0 flex-1 flex-col gap-0.5">
    {#if !top}
      <header class="flex flex-wrap items-baseline gap-x-2.5">
        <span class="text-sm font-bold">{nameOf(me)}</span>
        <span class={['text-xs', p.error ? 'font-bold text-error-text' : 'text-meta']}>
          {p.error ? 'Not sent' : 'Sending…'}
        </span>
      </header>
    {/if}
    <div class="text-ink-2"><Rendered blocks={parse(p.body)} /></div>
    {#each p.file_names as name, i (i)}
      <p class="text-[13px] text-ink-2">{name}</p>
    {/each}
    {#if top && !p.error}
      <span class="text-xs text-meta">Sending…</span>
    {/if}
    {#if p.error && top}
      <div class="mt-1 flex flex-wrap items-center gap-2">
        <span class="text-xs font-bold text-error-text">Not sent.</span>
        <span class="text-xs text-meta">{p.error}</span>
        <button class="btn btn-primary h-9" onclick={() => retry(p)}>Retry</button>
        <button class="btn h-9" onclick={() => discard(p)}>Discard</button>
      </div>
    {:else if p.error}
      <Problem class="mt-1" text={p.error} />
      <div class="mt-1 flex gap-2">
        <button class="btn btn-primary" onclick={() => retry(p)}>Retry</button>
        <button class="btn" onclick={() => discard(p)}>Discard</button>
      </div>
    {/if}
  </div>
</article>
