<script lang="ts">
  import type { Snippet } from 'svelte'
  import type { Block, Inline } from '../lib/api'
  import { highlight } from '../lib/highlight'
  import { app } from '../lib/state.svelte'
  import { mentionLabel } from '@budgiechat/core'
  import { toggleCard } from './UserCard.svelte'

  // Draws the tree parse() makes of a body. Code is plain until its highlight loads.
  // tail goes at the end of the last paragraph, like "(edited)". inLink: the whole
  // body sits in a link, so mention chips are not buttons.
  let {
    blocks,
    tail,
    inLink = false,
  }: { blocks: Block[]; tail?: Snippet; inLink?: boolean } = $props()

  const safeHref = (href: string) => /^(https?:|mailto:)/i.test(href)
  const isMe = (v: string) => v === app.me?.id || v === 'channel' || v === 'here'
</script>

{#snippet inline(nodes: Inline[], link = inLink)}
  {#each nodes as n, i (i)}
    {#if n.t === 'text'}
      {n.v}
    {:else if n.t === 'br'}
      <br />
    {:else if n.t === 'code'}
      <code class="rounded-md bg-hover px-1.5 py-0.5 font-mono text-[0.875em]">{n.v}</code>
    {:else if n.t === 'mention'}
      {@const everyone = n.v === 'channel' || n.v === 'here'}
      {@const user = app.users[n.v]}
      {#if user && !everyone && !link}
        <!-- a click opens the card; a drag that selects text does not (see toggleCard) -->
        <button
          type="button"
          class={[
            'inline cursor-pointer rounded-md px-1 font-bold select-text hover:underline',
            isMe(n.v)
              ? 'bg-mention-chip text-mention-ink hover:bg-[#f5d064] active:bg-[#efc53f] aria-expanded:bg-[#efc53f]'
              : 'bg-accent/10 text-accent hover:bg-accent/18 active:bg-accent/26 aria-expanded:bg-accent/26',
          ]}
          aria-haspopup="dialog"
          aria-expanded="false"
          onclick={(e) => toggleCard(n.v, e.currentTarget)}>@{mentionLabel(user)}</button
        >
      {:else}
        <span
          class={[
            'rounded-md px-1 font-bold',
            !user && !everyone
              ? 'bg-hover text-ink-2'
              : isMe(n.v)
                ? 'bg-mention-chip text-mention-ink'
                : 'bg-accent/10 text-accent',
          ]}>@{everyone ? n.v : mentionLabel(user)}</span
        >
      {/if}
    {:else if n.t === 'b'}
      <strong>{@render inline(n.c, link)}</strong>
    {:else if n.t === 'i'}
      <em>{@render inline(n.c, link)}</em>
    {:else if n.t === 's'}
      <s>{@render inline(n.c, link)}</s>
    {:else if n.t === 'a' && safeHref(n.href)}
      <a href={n.href} target="_blank" rel="noopener noreferrer" class="link">
        {@render inline(n.c, true)}
      </a>
    {:else if n.t === 'a'}
      {@render inline(n.c, link)}
    {/if}
  {/each}
{/snippet}

{#snippet blockList(nodes: Block[], outer = false)}
  {#each nodes as b, i (i)}
    {#if b.t === 'p'}
      <!-- one line: pre-wrap would show the line breaks around it -->
      <!-- prettier-ignore -->
      <p class="leading-normal whitespace-pre-wrap">{@render inline(b.c)}{#if outer && tail && i === nodes.length - 1}{' '}{@render tail()}{/if}</p>
    {:else if b.t === 'pre'}
      <pre
        class="overflow-x-auto rounded-xl border border-line bg-stage px-3.5 py-2.5 font-mono text-[13px] leading-relaxed"><code
          >{#await b.lang ? highlight(b.lang, b.v) : null}{b.v}{:then toks}{#if toks}{#each toks as tok, j (j)}<span
                  class="tok-{tok.k}">{tok.v}</span
                >{/each}{:else}{b.v}{/if}{/await}</code
        ></pre>
    {:else if b.t === 'quote'}
      <blockquote class="border-l-4 border-edge pl-3 text-ink-2">
        {@render blockList(b.c)}
      </blockquote>
    {:else if b.t === 'ul'}
      <ul class="list-disc pl-6">{@render blockList(b.c)}</ul>
    {:else if b.t === 'ol'}
      <ol class="list-decimal pl-6" start={b.start}>{@render blockList(b.c)}</ol>
    {:else if b.t === 'li'}
      <li>{@render blockList(b.c)}</li>
    {/if}
  {/each}
{/snippet}

<div class="space-y-1.5 break-words">
  {@render blockList(blocks, true)}
  {#if tail && blocks.at(-1)?.t !== 'p'}{@render tail()}{/if}
</div>
