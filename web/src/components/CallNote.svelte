<script lang="ts">
  import { call } from '../lib/call.svelte'

  // Trouble in the call I am in. A microphone that is gone leaves the call working,
  // so it is amber; the rest is red.
  const mic = $derived(/microphone/i.test(call.error))
</script>

{#if call.channel && call.error}
  <p
    role="status"
    class={[
      'rounded-[10px] px-2.5 py-2 text-xs leading-snug',
      mic ? 'bg-new-bg text-new-ink' : 'bg-error-bg text-alarm-ink',
    ]}
  >
    {call.error}
  </p>
{/if}
