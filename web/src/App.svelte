<script lang="ts">
  import { onMount } from 'svelte'
  import { MediaQuery } from 'svelte/reactivity'
  import CallMedia from './components/CallMedia.svelte'
  import CallPhone from './components/CallPhone.svelte'
  import ConfirmDialog from './components/ConfirmDialog.svelte'
  import Logo from './components/Logo.svelte'
  import Problem from './components/Problem.svelte'
  import ReportDialog from './components/ReportDialog.svelte'
  import Sidebar from './components/Sidebar.svelte'
  import UserCard from './components/UserCard.svelte'
  import UnlockKeys from './components/UnlockKeys.svelte'
  import { ApiError, errorText } from './lib/api'
  import { watchPageExit } from './lib/call.svelte'
  import { watchClock } from './lib/dnd.svelte'
  import { active, e2e, keyAlarm, myKey } from './lib/e2e.svelte'
  import { badge, badgeCount, homeChannel } from '@budgiechat/core'
  import { client, s } from './lib/client.svelte'
  import { channelPath } from './lib/route'
  import { currentRoute, followLink, navigate } from './lib/router.svelte'
  import { app, members, watchSession } from './lib/state.svelte'
  import { keepInView } from './lib/viewport'
  import Admin from './pages/Admin.svelte'
  import Browse from './pages/Browse.svelte'
  import Call from './pages/Call.svelte'
  import Channel from './pages/Channel.svelte'
  import ChannelSettings from './pages/ChannelSettings.svelte'
  import Invite from './pages/Invite.svelte'
  import Login from './pages/Login.svelte'
  import NewDM from './pages/NewDM.svelte'
  import Profile from './pages/Profile.svelte'
  import Reset from './pages/Reset.svelte'
  import Reminders from './pages/Reminders.svelte'
  import Search from './pages/Search.svelte'
  import Setup from './pages/Setup.svelte'

  let status = $state<'loading' | 'in' | 'out' | 'error'>('loading')
  let bootError = $state('')
  const route = $derived(currentRoute())

  async function boot() {
    status = 'loading'
    try {
      // me, my keys, then the socket; core also asks for lost keys once the channels are in
      await client.start()
      status = 'in'
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) {
        status = 'out'
      } else {
        bootError = errorText(e)
        status = 'error'
      }
    }
  }
  onMount(boot)
  onMount(watchSession)
  onMount(watchPageExit)
  onMount(keepInView)
  onMount(watchClock)

  // logged out, every page but the public ones asks to log in
  $effect(() => {
    if (status === 'out' && !['login', 'setup', 'invite', 'reset'].includes(route.name)) {
      navigate('/login', true)
    }
  })

  // logged in, log in and setup lead into the app
  $effect(() => {
    if (status === 'in' && (route.name === 'login' || route.name === 'setup')) navigate('/', true)
  })

  // a phone shows the inbox or one page; wider screens show both side by side
  const wide = new MediaQuery('min-width: 768px')

  // home is #general, or the first channel; on a phone home is the inbox
  $effect(() => {
    if (route.name !== 'home' || !app.ready || !wide.current) return
    const first = homeChannel(s())
    navigate(first ? channelPath(first.id) : '/browse', true)
  })

  // what is on screen: the server needs it for typing events, core to read and to load again
  $effect(() => {
    if (status !== 'in') return
    if (route.name === 'channel') client.socket.setView(route.id, route.rootId)
    else client.socket.setView()
  })

  // presence: core asks for the people in dms and the authors on screen; a channel's
  // settings page adds its members
  $effect(() => {
    if (status !== 'in') return
    client.watchAlso(route.name === 'settings' ? (members.get(route.id) ?? []) : [])
  })

  // unread dm messages and mentions in the tab title, like the phone badge
  $effect(() => {
    const n = badgeCount(s())
    document.title = n ? `(${badge(n)}) Budgie` : 'Budgie'
  })
</script>

<svelte:document onclick={followLink} />

{#snippet starting(text: string)}
  <div class="flex min-h-dvh flex-col items-center justify-center gap-4 px-4">
    <Logo />
    <p class="text-ink-2">{text}</p>
  </div>
{/snippet}

<ConfirmDialog />
<ReportDialog />
<UserCard />

{#if status === 'loading'}
  {@render starting('Loading…')}
{:else if status === 'error'}
  <div class="flex min-h-dvh flex-col items-center justify-center gap-4 px-4">
    <Logo />
    <Problem class="max-w-[420px]" text={bootError} />
    <button class="btn" onclick={boot}>Try again</button>
  </div>
{:else if route.name === 'setup'}
  <Setup />
{:else if route.name === 'invite'}
  <Invite token={route.token} />
{:else if route.name === 'reset'}
  <Reset token={route.token} />
{:else if status === 'out'}
  <Login />
{:else if !app.ready}
  {@render starting('Connecting…')}
{:else}
  {@const home = route.name === 'home'}
  <CallMedia />
  <!-- fixed: the page itself never scrolls, so the headers stay on top -->
  <div
    class="fixed inset-x-0 top-[var(--seen-top,0px)] flex h-[var(--seen-height,100dvh)] gap-3 bg-desk p-3 text-ink max-md:gap-0 max-md:p-0"
  >
    <Sidebar class="max-md:w-full max-md:rounded-none {home ? '' : 'max-md:hidden'}" />
    <main
      class="flex min-w-0 flex-1 flex-col overflow-hidden rounded-[20px] bg-stage max-md:rounded-none {home
        ? 'max-md:hidden'
        : ''}"
    >
      {#if active() && (!myKey() || keyAlarm())}
        <UnlockKeys />
      {:else if active() && e2e.noRecovery}
        <!-- it never stops writing -->
        <p class="bg-new-bg px-6 py-2.5 text-sm font-semibold text-new-ink">
          You have no recovery code yet. <a class="underline" href="/profile">Make one</a> so a lost password
          does not lock your messages.
        </p>
      {/if}
      {#if app.parked}
        <p class="bg-new-bg px-6 py-2.5 text-sm font-semibold text-new-ink">
          Budgie is open in many other tabs, so this one paused.
          <button class="underline" onclick={() => client.socket.unpark()}>Connect this tab</button>
        </p>
      {:else if !app.online}
        <p class="bg-new-bg px-6 py-2.5 text-sm font-semibold text-new-ink">
          Connection lost. Reconnecting…
        </p>
      {/if}
      {#if route.name === 'channel'}
        {#key route.id}
          <Channel id={route.id} rootId={route.rootId} />
        {/key}
      {:else if route.name === 'settings'}
        {#key route.id}
          <ChannelSettings id={route.id} />
        {/key}
      {:else if route.name === 'browse'}
        <Browse />
      {:else if route.name === 'newdm'}
        <NewDM />
      {:else if route.name === 'search'}
        <Search />
      {:else if route.name === 'reminders'}
        <Reminders />
      {:else if route.name === 'profile'}
        <Profile />
      {:else if route.name === 'admin'}
        <Admin />
      {:else if route.name === 'call'}
        <Call />
      {:else if route.name === 'notfound'}
        <p class="p-6">This page does not exist. <a class="link" href="/">Go home</a></p>
      {/if}
      <!-- the channel and the thread have it over their composer, the call page is the call -->
      {#if route.name !== 'channel' && route.name !== 'call'}
        <CallPhone class="p-3" />
      {/if}
    </main>
  </div>
{/if}
