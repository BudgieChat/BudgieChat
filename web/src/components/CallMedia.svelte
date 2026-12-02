<script lang="ts">
  import { ringsLoud } from '@budgiechat/core'
  import { devices, media, voices } from '../lib/call.svelte'
  import { s } from '../lib/client.svelte'
  import { myDnd } from '../lib/dnd.svelte'
  import { startRing, stopRing } from '../lib/ring'

  // What a call needs on every page and shows nowhere: the voices and the ring.
  // The notification of a ring is core's. In do not disturb only the card shows.
  const loud = $derived(ringsLoud(s(), !!myDnd()?.quiet))

  $effect(() => {
    if (loud) startRing()
    else stopRing()
  })

  function speaker(el: HTMLAudioElement, id: string | undefined) {
    const set = (d: string | undefined) => {
      if (d) void (el as unknown as { setSinkId?: (d: string) => Promise<void> }).setSinkId?.(d)
    }
    set(id)
    return { update: set }
  }
</script>

{#each voices() as stream (stream)}
  <audio autoplay use:media={stream} use:speaker={devices.speaker}></audio>
{/each}
