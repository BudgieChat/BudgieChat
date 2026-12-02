<script lang="ts">
  import type { HTMLButtonAttributes } from 'svelte/elements'
  import Icon from './Icon.svelte'

  // A primary button that says Saved for a moment after it worked (see flash).
  let {
    label = 'Save',
    saved = false,
    class: cls = '',
    ...rest
  }: HTMLButtonAttributes & { label?: string; saved?: boolean; class?: string } = $props()
</script>

<button
  {...rest}
  class={[
    'btn',
    saved ? 'border-ok-line bg-ok-bg font-bold text-ok-text hover:bg-ok-bg' : 'btn-primary',
    cls,
  ]}
>
  {#if saved}<Icon name="check" size={18} />Saved{:else}{label}{/if}
</button>
<span class="sr-only" role="status">{saved ? 'Saved' : ''}</span>
