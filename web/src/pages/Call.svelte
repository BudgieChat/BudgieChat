<script lang="ts">
  import { onMount } from 'svelte'
  import CallNote from '../components/CallNote.svelte'
  import CallPeople from '../components/CallPeople.svelte'
  import Icon from '../components/Icon.svelte'
  import {
    call,
    callName,
    client,
    devices,
    here,
    loadDevices,
    pickMic,
    pickSpeaker,
    watchedSharer,
    hideScreen,
  } from '../lib/call.svelte'
  import { channelPath } from '../lib/route'
  import { navigate } from '../lib/router.svelte'
  import { nameOf } from '../lib/state.svelte'

  // The call on a phone: an ordinary page, so Back works and the list scrolls with it.
  onMount(loadDevices)

  const users = $derived(here()?.users.length ?? 0)
  const back = $derived(call.channel ? channelPath(call.channel) : '/')

  function leave() {
    const to = back
    client.leave()
    navigate(to, true)
  }
</script>

<header class="flex items-center gap-3.5 border-b border-line bg-panel py-3.5 pr-4 pl-3">
  <a class="btn-icon" href={back} aria-label="Back to messages" title="Back to messages"
    ><Icon name="back" /></a
  >
  <div class="flex min-w-0 flex-col">
    <h1 class="truncate text-[22px] leading-tight font-bold tracking-tight">
      {call.channel ? callName(call.channel) : 'Call'}
    </h1>
    {#if call.channel}
      <span class="text-xs text-meta">Call · {users === 1 ? '1 person' : `${users} people`}</span>
    {/if}
  </div>
</header>

{#if call.channel}
  <div class="flex min-h-0 flex-1 flex-col gap-4.5 overflow-y-auto px-3 py-4">
    <CallNote />
    {#if watchedSharer()}
      <a
        class="btn h-12 justify-start gap-2.5 px-3 text-sm"
        href={back}
        onclick={() => hideScreen(false)}
      >
        <Icon name="display" />Watch {nameOf(watchedSharer()!)}’s screen
      </a>
    {/if}
    <section class="flex flex-col gap-1.5">
      <h2 class="text-[13px] font-bold text-ink-2">In this call</h2>
      <CallPeople rowClass="min-h-12" />
    </section>
    {#if devices.mics.length}
      <div class="flex flex-col gap-1.5">
        <label class="text-[13px] font-semibold" for="call-mic">Microphone</label>
        <select
          id="call-mic"
          class="input"
          value={devices.mic ?? devices.mics[0].deviceId}
          onchange={(e) => pickMic(e.currentTarget.value)}
        >
          {#each devices.mics as d (d.deviceId)}<option value={d.deviceId}>{d.label}</option>{/each}
        </select>
      </div>
    {/if}
    {#if devices.speakers.length}
      <div class="flex flex-col gap-1.5">
        <label class="text-[13px] font-semibold" for="call-speaker">Speaker</label>
        <select
          id="call-speaker"
          class="input"
          value={devices.speaker ?? devices.speakers[0].deviceId}
          onchange={(e) => pickSpeaker(e.currentTarget.value)}
        >
          {#each devices.speakers as d (d.deviceId)}<option value={d.deviceId}>{d.label}</option
            >{/each}
        </select>
      </div>
    {/if}
  </div>
  <div class="flex gap-2 border-t border-line bg-panel px-3 pt-2.5 pb-3">
    <button
      class={[
        'btn h-12 flex-1',
        call.muted && 'border-alarm-line bg-error-bg text-error-text hover:bg-error-bg',
      ]}
      aria-pressed={call.muted}
      onclick={() => client.toggleMute()}
    >
      <Icon name={call.muted ? 'mic-mute-fill' : 'mic'} size={18} />{call.muted ? 'Unmute' : 'Mute'}
    </button>
    <button class="btn btn-danger h-12 flex-1" onclick={leave}>
      <Icon name="telephone-x" size={18} />Leave
    </button>
  </div>
{:else}
  <p class="p-6">You are not in a call. <a class="link" href="/">Go home</a></p>
{/if}
