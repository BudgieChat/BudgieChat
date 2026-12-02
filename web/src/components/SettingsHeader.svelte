<script lang="ts">
  import { app } from '../lib/state.svelte'
  import Icon from './Icon.svelte'
  import PageHeader from './PageHeader.svelte'

  // Settings has two tabs; admins see both, members only their profile.
  let { tab }: { tab: 'profile' | 'admin' } = $props()

  const TABS = [
    { id: 'profile', href: '/profile', label: 'Profile', icon: 'user' },
    { id: 'admin', href: '/admin', label: 'Admin', icon: 'shield' },
  ] as const
</script>

<PageHeader title="Settings" />

{#if app.me?.role === 'admin'}
  <nav aria-label="Settings sections" class="px-6 pt-5 max-md:px-4">
    <div class="inline-flex gap-1 rounded-[14px] bg-hover p-1">
      {#each TABS as t (t.id)}
        <a
          href={t.href}
          aria-current={tab === t.id ? 'page' : undefined}
          class={[
            'inline-flex h-10 items-center gap-2 rounded-[10px] px-[18px] text-[13px]',
            tab === t.id
              ? 'bg-white font-bold text-ink shadow-[0_1px_3px_rgba(24,32,27,0.12)]'
              : 'font-semibold text-ink-2 hover:bg-white/60',
          ]}><Icon name={t.icon} size={18} />{t.label}</a
        >
      {/each}
    </div>
  </nav>
{/if}
