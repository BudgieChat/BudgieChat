<script lang="ts">
  import { focusChoice } from '../lib/dnd.svelte'

  // All quiet or Focus. Without a license Focus shows, but cannot be picked.
  let {
    focus,
    onpick,
    class: cls = '',
  }: { focus: boolean; onpick: (focus: boolean) => void; class?: string } = $props()

  const choice = $derived(focusChoice())
  const ITEM =
    'inline-flex h-10 flex-1 cursor-pointer items-center justify-center gap-2 rounded-[10px] px-4 text-[13px] whitespace-nowrap'
  const ON = 'bg-white font-bold text-ink shadow-[0_1px_3px_rgba(24,32,27,0.12)]'
  const OFF = 'font-semibold text-ink-2 hover:bg-white/60'
</script>

{#if choice !== 'none'}
  <div class="flex gap-1 rounded-[14px] bg-hover p-1 {cls}" role="group" aria-label="Kind">
    <button class={[ITEM, focus ? OFF : ON]} aria-pressed={!focus} onclick={() => onpick(false)}
      >All quiet</button
    >
    <button
      class={[ITEM, focus ? ON : OFF, choice === 'pro' && 'cursor-not-allowed opacity-60']}
      aria-pressed={focus}
      disabled={choice === 'pro'}
      onclick={() => onpick(true)}
    >
      Focus
      {#if choice === 'pro'}<span class="chip bg-accent text-white">Pro</span>{/if}
    </button>
  </div>
{/if}
