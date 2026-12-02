<script lang="ts">
  import { quietNow } from '../lib/dnd.svelte'
  import { presenceOf } from '@budgiechat/core'
  import { s } from '../lib/client.svelte'
  import { app } from '../lib/state.svelte'

  // The photo, or the initials on a soft color picked from the user id. With
  // presence, a ring shows the status: solid online, dashed away, none offline
  // or in do not disturb, where its sign says more.
  let {
    userId,
    size = 'md',
    presence = false,
  }: { userId: string; size?: 'xs' | 'sm' | 'md' | 'lg'; presence?: boolean } = $props()

  const COLORS = [
    'bg-[#cfe6d7] text-[#14462c]',
    'bg-[#fce3b0] text-[#6b4500]',
    'bg-[#d6e2f5] text-[#1e3a66]',
    'bg-[#f3d3cc] text-[#6e2416]',
    'bg-[#e3daf2] text-[#3f2a66]',
    'bg-[#cde8e4] text-[#0f4a44]',
  ]
  const BOX = {
    xs: 'size-[22px] text-xs max-md:size-[26px]', // the sidebar; bigger rows on a phone
    sm: 'size-7 text-xs',
    md: 'size-8 text-[13px]',
    lg: 'size-20 text-[28px]',
  }

  const user = $derived(app.users[userId])
  const name = $derived(user?.display_name ?? '?')
  // one letter on the small sizes, so 13px still fits
  const initials = $derived(
    name
      .split(/\s+/)
      .slice(0, size === 'xs' || size === 'sm' ? 1 : 2)
      .map((w) => w[0]?.toLocaleUpperCase())
      .join(''),
  )
  // the server tells others about me, not me: here I am online while the page is open
  const status = $derived(presenceOf(s(), userId))
  const ring = $derived(
    quietNow(userId)
      ? 'border-transparent'
      : status === 'online'
        ? 'border-online'
        : status === 'away'
          ? 'border-dashed border-away'
          : 'border-transparent',
  )
</script>

{#snippet face()}
  {#if user?.avatar_url}
    <img src={user.avatar_url} alt="" class="{BOX[size]} shrink-0 rounded-full object-cover" />
  {:else}
    <span
      class="flex shrink-0 items-center justify-center rounded-full font-bold {BOX[size]} {COLORS[
        Number(userId.slice(-2)) % COLORS.length
      ]}"
      aria-hidden="true">{initials}</span
    >
  {/if}
{/snippet}

{#if presence}
  <span
    class="flex shrink-0 rounded-full {size === 'lg'
      ? 'border-[3px] p-[3px]'
      : 'border-2 p-px'} {ring}"
    title={status}
  >
    {@render face()}
  </span>
{:else}
  {@render face()}
{/if}
