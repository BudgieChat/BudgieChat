<script lang="ts">
  import { callOrder } from '@budgiechat/core'
  import {
    call,
    callName,
    canShare,
    client,
    devices,
    here,
    loadDevices,
    media,
    pickMic,
    pickSpeaker,
    sharedScreen,
    watchedSharer,
    hideScreen,
  } from '../lib/call.svelte'
  import { channelPath } from '../lib/route'
  import { currentRoute, navigate } from '../lib/router.svelte'
  import { app, nameOf } from '../lib/state.svelte'
  import CallFace from './CallFace.svelte'
  import CallNote from './CallNote.svelte'
  import CallNotice from './CallNotice.svelte'
  import CallPeople from './CallPeople.svelte'
  import Icon from './Icon.svelte'

  // The call in the sidebar: the same place on every page, and the conversation
  // keeps its room. A phone has CallPhone instead.
  const FACES = 7

  let { class: cls = '' }: { class?: string } = $props()

  const route = $derived(currentRoute())
  const users = $derived(callOrder(here()?.users ?? [], call.speaking, here()?.sharer))
  const talking = $derived(users.filter((u) => call.speaking.includes(u.id)))
  const sharer = $derived(here()?.sharer)
  // the whole screen is on this page; anywhere else a small picture stays here
  const onStage = $derived(
    route.name === 'channel' && route.id === call.channel && !route.rootId && !call.screenHidden,
  )
  const live = $derived(call.status === 'connected')
  const line = $derived.by(() => {
    if (call.status === 'joining' || call.status === 'connecting') return 'Connecting…'
    if (call.status === 'reconnecting') return 'Reconnecting…'
    if (talking.length) {
      const names = talking.map((u) => nameOf(u.id)).join(', ')
      return `${names} ${talking.length === 1 ? 'is' : 'are'} talking`
    }
    if (call.sharing) return 'Everyone in the call sees it'
    return users.length === 1 ? '1 person' : `${users.length} people`
  })

  let panel = $state<'' | 'people' | 'devices'>('')
  let root: HTMLElement | undefined = $state()

  function toggle(name: 'people' | 'devices') {
    panel = panel === name ? '' : name
    if (panel === 'devices') void loadDevices()
  }

  // a click anywhere else closes what is open
  function outside(e: MouseEvent) {
    if (panel && !root?.contains(e.target as Node)) panel = ''
  }

  function watch() {
    hideScreen(false)
    navigate(channelPath(call.channel!))
  }
</script>

<svelte:document onclick={outside} onkeydown={(e) => e.key === 'Escape' && (panel = '')} />

{#snippet choice(selected: boolean, label: string, pick: () => void)}
  <button
    role="menuitemradio"
    aria-checked={selected}
    class={[
      'flex h-10 w-full cursor-pointer items-center gap-2.5 rounded-[10px] px-3 text-left text-sm hover:bg-hover',
      selected && 'font-bold',
    ]}
    onclick={pick}
  >
    <span class="flex w-[18px] shrink-0 text-accent"
      >{#if selected}<Icon name="check" size={18} />{/if}</span
    >
    <span class="truncate">{label}</span>
  </button>
{/snippet}

<div class="flex flex-col gap-2 {cls}">
  <CallNotice />

  {#if call.channel}
    <div
      bind:this={root}
      role="region"
      aria-label="Call"
      class="relative flex flex-col gap-2 rounded-2xl border border-mine-line bg-mine px-3 pt-2.5 pb-3"
    >
      {#if panel === 'people'}
        <div
          role="dialog"
          aria-label="Everyone in the call"
          class="absolute inset-x-0 bottom-full z-30 mb-2 flex max-h-[416px] flex-col gap-1.5 overflow-y-auto rounded-[14px] border border-edge bg-white p-2.5 shadow-[0_14px_32px_rgba(24,32,27,0.16)]"
        >
          <div class="flex items-baseline gap-2 px-2 py-0.5">
            <h2 class="text-[13px] font-bold">In this call</h2>
            <span class="text-xs text-meta">{users.length} of 25</span>
          </div>
          <CallPeople />
        </div>
      {:else if panel === 'devices'}
        <div
          role="menu"
          aria-label="Microphone and speaker"
          class="absolute inset-x-0 bottom-full z-30 mb-2 flex flex-col gap-0.5 rounded-[14px] border border-edge bg-white p-1.5 shadow-[0_14px_32px_rgba(24,32,27,0.16)]"
        >
          {#if devices.mics.length}
            <span class="px-3 pt-1.5 pb-0.5 text-xs font-bold text-meta">Microphone</span>
            {#each devices.mics as d (d.deviceId)}
              {@render choice(
                (devices.mic ?? devices.mics[0].deviceId) === d.deviceId,
                d.label,
                () => pickMic(d.deviceId),
              )}
            {/each}
          {:else}
            <p class="px-3 py-2 text-[13px] text-ink-2">
              The browser does not let Budgie use a microphone.
            </p>
          {/if}
          {#if devices.speakers.length}
            <span aria-hidden="true" class="mx-1.5 my-1 h-px bg-line"></span>
            <span class="px-3 pt-1.5 pb-0.5 text-xs font-bold text-meta">Speaker</span>
            {#each devices.speakers as d (d.deviceId)}
              {@render choice(
                (devices.speaker ?? devices.speakers[0].deviceId) === d.deviceId,
                d.label,
                () => pickSpeaker(d.deviceId),
              )}
            {/each}
          {/if}
        </div>
      {/if}

      <a
        href={channelPath(call.channel)}
        class="flex min-w-0 items-center gap-1.5 text-sm font-bold hover:underline"
      >
        <span
          aria-hidden="true"
          class={['size-2 shrink-0 rounded-full', live ? 'bg-online' : 'bg-away']}
        ></span>
        {#if app.channels[call.channel]?.kind !== 'dm'}
          <Icon name={app.channels[call.channel]?.kind === 'private' ? 'lock' : 'hash'} size={14} />
        {/if}
        <span class="truncate">
          {app.channels[call.channel]?.name ?? callName(call.channel)}
        </span>
      </a>

      {#if watchedSharer() && !onStage}
        <button
          class="relative block cursor-pointer overflow-hidden rounded-[10px] bg-[#0f1411] text-white"
          title="Watch {nameOf(watchedSharer()!)}’s screen"
          onclick={watch}
        >
          <!-- svelte-ignore a11y_media_has_caption -->
          <video
            class="aspect-video w-full object-contain"
            autoplay
            playsinline
            muted
            use:media={sharedScreen()}
          ></video>
          <span
            class="absolute bottom-1.5 left-1.5 inline-flex h-6 items-center gap-1.5 rounded-lg bg-[#0f1411]/82 px-2 text-xs font-semibold"
            ><Icon name="display" size={14} />{nameOf(watchedSharer()!)}’s screen</span
          >
        </button>
      {/if}

      {#if users.length}
        <div class="flex flex-wrap items-center gap-1.5 px-0.5 py-1">
          {#each users.length > FACES ? users.slice(0, FACES - 1) : users as u (u.id)}
            <CallFace
              id={u.id}
              talking={call.speaking.includes(u.id)}
              muted={u.muted}
              sharing={u.id === sharer}
            />
          {/each}
          {#if users.length > FACES}
            <button
              class="flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-full border border-edge bg-white text-xs font-bold hover:bg-hover"
              title="Everyone in the call"
              onclick={() => toggle('people')}>+{users.length - FACES + 1}</button
            >
          {/if}
        </div>
      {/if}
      <span class="text-xs leading-snug text-ink-2">{line}</span>
      <CallNote />
      {#if call.sharing}
        <div
          class="flex items-center gap-2 rounded-[10px] bg-white py-1.5 pr-1.5 pl-2.5 text-xs font-semibold"
        >
          <Icon name="display-fill" size={14} class="text-accent" />
          <span class="flex-1">You are sharing your screen</span>
          <button class="btn h-8 px-3" onclick={() => client.stopShare()}>Stop</button>
        </div>
      {/if}

      <div class="flex items-center gap-1.5">
        <button
          class={[
            'btn-icon',
            call.muted && 'border-alarm-line bg-error-bg text-error-text hover:bg-error-bg',
          ]}
          aria-pressed={call.muted}
          aria-label={call.muted ? 'Unmute' : 'Mute'}
          title={call.muted ? 'Unmute' : 'Mute'}
          onclick={() => client.toggleMute()}
          ><Icon name={call.muted ? 'mic-mute-fill' : 'mic'} /></button
        >
        {#if canShare()}
          {#if call.sharing}
            <button
              class="btn-icon border-accent bg-accent text-white hover:bg-accent-dark"
              aria-pressed="true"
              aria-label="Stop sharing"
              title="Stop sharing"
              onclick={() => client.stopShare()}><Icon name="display-fill" /></button
            >
          {:else}
            <button
              class="btn-icon"
              disabled={!!sharer || !live}
              aria-label={sharer ? `${nameOf(sharer)} is sharing` : 'Share screen'}
              title={sharer ? `${nameOf(sharer)} is sharing` : 'Share screen'}
              onclick={() => client.startShare()}><Icon name="display" /></button
            >
          {/if}
        {/if}
        <button
          class={['btn-icon', panel === 'people' && 'bg-hover']}
          aria-expanded={panel === 'people'}
          aria-label="Everyone in the call"
          title="Everyone in the call"
          onclick={() => toggle('people')}><Icon name="people" /></button
        >
        <button
          class={['btn-icon', panel === 'devices' && 'bg-hover']}
          aria-expanded={panel === 'devices'}
          aria-label="Microphone and speaker"
          title="Microphone and speaker"
          onclick={() => toggle('devices')}><Icon name="gear" /></button
        >
        <button class="btn btn-danger min-w-0 flex-1 gap-1.5 px-2" onclick={() => client.leave()}>
          <Icon name="telephone-x" size={18} />Leave
        </button>
      </div>
    </div>
  {/if}
</div>
