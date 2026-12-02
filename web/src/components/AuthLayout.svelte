<script lang="ts">
  import type { Snippet } from 'svelte'
  import Logo from './Logo.svelte'

  // Log in, setup and invite: one card on the desk.
  let {
    title,
    lead = '',
    children,
    footer,
  }: { title: string; lead?: string; children: Snippet; footer?: Snippet } = $props()
</script>

<main class="flex min-h-dvh items-center justify-center bg-desk px-4 py-12">
  <div class="flex w-full max-w-[420px] flex-col gap-6">
    <Logo big />
    <div
      class="flex flex-col gap-[18px] rounded-[20px] bg-panel p-8 shadow-[0_10px_30px_rgba(24,32,27,0.06)] max-md:p-6"
    >
      <div class="flex flex-col gap-1">
        <h1 class="text-[28px] font-bold tracking-tight">{title}</h1>
        {#if lead}<p class="text-sm text-ink-2">{lead}</p>{/if}
      </div>
      {@render children()}
    </div>
    {#if footer}<p class="text-[13px] text-ink-2">{@render footer()}</p>{/if}
  </div>
</main>
