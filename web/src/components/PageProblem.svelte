<script lang="ts">
  import Icon from './Icon.svelte'

  // In place of what could not load.
  let { text, onretry }: { text: string; onretry?: () => void } = $props()
</script>

<div class="flex flex-1 flex-col items-center justify-center gap-3 px-4 py-12 text-center">
  <span class="flex size-12 items-center justify-center rounded-2xl bg-error-bg text-error-text">
    <Icon name="alert" size={24} />
  </span>
  <p class="max-w-[420px] text-sm leading-normal text-ink-2" role="alert">{text}</p>
  {#if onretry}<button class="btn" onclick={onretry}>Try again</button>{/if}
</div>
