<script lang="ts">
  import Icon from './Icon.svelte'

  // One line that says what went wrong, or with done what went well.
  let {
    text,
    done = false,
    class: cls = '',
  }: { text: string; done?: boolean; class?: string } = $props()
</script>

<p
  class={[
    'flex items-start gap-2 text-[13px] leading-[18px]',
    done ? 'text-ok-text' : 'text-error-text',
    cls,
  ]}
  role={done ? 'status' : 'alert'}
>
  <Icon name={done ? 'ok' : 'alert-fill'} size={16} class="mt-px" /><span class="min-w-0"
    >{text}</span
  >
</p>
