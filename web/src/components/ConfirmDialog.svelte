<script lang="ts">
  import { question } from '../lib/confirm.svelte'

  // Esc, the first button or a click on the dark part says no. That button gets
  // the focus, so Enter does not confirm by accident.
  let dialog: HTMLDialogElement

  $effect(() => {
    if (question.current && !dialog.open) dialog.showModal()
  })

  function close(ok: boolean) {
    const q = question.current
    question.current = null
    if (dialog.open) dialog.close()
    q?.answer(ok)
  }
</script>

<dialog
  bind:this={dialog}
  aria-labelledby="confirm-title"
  class="m-auto w-[min(440px,calc(100vw-32px))] rounded-[20px] bg-panel p-0 text-ink shadow-[0_24px_60px_rgba(24,32,27,0.24)] backdrop:bg-[rgba(24,32,27,0.45)]"
  oncancel={(e) => {
    e.preventDefault()
    close(false)
  }}
  onclick={(e) => e.target === dialog && close(false)}
>
  {#if question.current}
    <div class="p-6">
      <h2 id="confirm-title" class="text-lg leading-snug font-bold">{question.current.title}</h2>
      {#if question.current.body}
        <p class="mt-2 leading-normal text-ink-2">{question.current.body}</p>
      {/if}
      <div class="flex flex-wrap justify-end gap-2 pt-6">
        <!-- the first button gets the focus when the dialog opens -->
        <button class="btn" onclick={() => close(false)}>{question.current.cancel}</button>
        <button
          class={[
            'btn',
            question.current.calm
              ? 'btn-primary'
              : 'border-error-text bg-error-text font-bold text-white hover:bg-[#a82313]',
          ]}
          onclick={() => close(true)}>{question.current.confirm}</button
        >
      </div>
    </div>
  {/if}
</dialog>
