<script lang="ts">
  import { hideScreen, media, sharedScreen, watchedSharer } from '../lib/call.svelte'
  import { nameOf } from '../lib/state.svelte'
  import Avatar from './Avatar.svelte'
  import Icon from './Icon.svelte'

  // The screen someone shares. Fit shows all of it; 100% shows it at its real size
  // and scrolls, for reading code. A phone is too narrow for the bar: two buttons
  // sit on the picture and it always fits.
  let fit = $state(true)
  let video: HTMLVideoElement | undefined = $state()

  function fullscreen() {
    const v = video as (HTMLVideoElement & { webkitEnterFullscreen?: () => void }) | undefined
    if (v?.requestFullscreen) void v.requestFullscreen()
    else v?.webkitEnterFullscreen?.() // iOS has only this one
  }
</script>

{#snippet zoom(value: boolean, label: string)}
  <button
    aria-pressed={fit === value}
    class={[
      'h-8 cursor-pointer rounded-lg px-3 text-[13px]',
      fit === value
        ? 'bg-white font-bold text-ink shadow-[0_1px_3px_rgba(24,32,27,0.12)]'
        : 'font-semibold text-ink-2',
    ]}
    onclick={() => (fit = value)}>{label}</button
  >
{/snippet}

<div
  class="flex min-h-0 min-w-0 flex-1 flex-col gap-2.5 py-3 pr-3 pl-4 max-md:flex-none max-md:p-0"
>
  <div class="flex flex-wrap items-center gap-2.5 max-md:hidden">
    <Avatar userId={watchedSharer()!} size="sm" />
    <span class="text-sm font-bold">{nameOf(watchedSharer()!)}’s screen</span>
    <div
      role="group"
      aria-label="Zoom"
      class="ml-auto inline-flex gap-0.5 rounded-[10px] bg-hover p-0.5"
    >
      {@render zoom(true, 'Fit')}
      {@render zoom(false, '100%')}
    </div>
    <button class="btn-icon" aria-label="Full screen" title="Full screen" onclick={fullscreen}
      ><Icon name="fullscreen" /></button
    >
    <button
      class="btn-icon"
      aria-label="Hide the screen"
      title="Hide the screen"
      onclick={() => hideScreen(true)}><Icon name="x" /></button
    >
  </div>
  <div class="relative min-h-0 flex-1 max-md:aspect-video max-md:flex-none max-md:bg-[#0f1411]">
    <div class={['absolute inset-0', !fit && 'overflow-auto max-md:overflow-hidden']}>
      <!-- svelte-ignore a11y_media_has_caption -->
      <video
        bind:this={video}
        class={[
          fit
            ? 'size-full object-contain object-top'
            : 'max-w-none max-md:size-full max-md:object-contain',
        ]}
        autoplay
        playsinline
        muted
        use:media={sharedScreen()}
      ></video>
    </div>
    <span class="absolute right-2 bottom-2 flex gap-2 md:hidden">
      <button
        class="inline-flex size-10 items-center justify-center rounded-xl bg-[#0f1411]/72 text-white"
        aria-label="Hide the screen"
        title="Hide the screen"
        onclick={() => hideScreen(true)}><Icon name="x" /></button
      >
      <button
        class="inline-flex size-10 items-center justify-center rounded-xl bg-[#0f1411]/72 text-white"
        aria-label="Full screen"
        title="Full screen"
        onclick={fullscreen}><Icon name="fullscreen" /></button
      >
    </span>
  </div>
</div>
