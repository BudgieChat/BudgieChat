<script lang="ts">
  import { nameOf } from '../lib/state.svelte'
  import Avatar from './Avatar.svelte'
  import Icon from './Icon.svelte'

  // A person in a call: a ring while talking, a small badge when muted or sharing.
  let {
    id,
    talking = false,
    muted = false,
    sharing = false,
  }: { id: string; talking?: boolean; muted?: boolean; sharing?: boolean } = $props()

  const title = $derived(
    nameOf(id) + (talking ? ', talking' : '') + (sharing ? ', sharing' : muted ? ', muted' : ''),
  )
</script>

<span
  {title}
  class={[
    'relative flex shrink-0 rounded-full',
    talking && 'shadow-[0_0_0_2px_white,0_0_0_4px_var(--color-accent)]',
  ]}
>
  <Avatar userId={id} />
  {#if sharing}
    <span
      class="absolute -right-[3px] -bottom-[3px] flex size-4 items-center justify-center rounded-full bg-accent text-white shadow-[0_0_0_1px_white]"
      ><Icon name="display-fill" size={10} /></span
    >
  {:else if muted}
    <span
      class="absolute -right-[3px] -bottom-[3px] flex size-4 items-center justify-center rounded-full bg-white text-error-text shadow-[0_0_0_1px_var(--color-alarm-line)]"
      ><Icon name="mic-mute-fill" size={10} /></span
    >
  {/if}
</span>
