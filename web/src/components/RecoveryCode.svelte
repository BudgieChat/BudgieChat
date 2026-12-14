<script lang="ts">
  // Shows a new recovery code once. The request that makes it real goes only
  // after "I saved it"; closing the dialog sends nothing.
  let dialog: HTMLDialogElement
  let code = $state('')
  let done: ((saved: boolean) => void) | undefined

  // show resolves once the user saved the code, and throws when they close it
  export function show(c: string): Promise<void> {
    code = c
    dialog.showModal()
    return new Promise((resolve, reject) => {
      done = (saved) => (saved ? resolve() : reject(new Error('Nothing was saved.')))
    })
  }

  function close(saved: boolean) {
    if (dialog.open) dialog.close()
    code = ''
    done?.(saved)
    done = undefined
  }
</script>

<dialog
  bind:this={dialog}
  aria-labelledby="recovery-title"
  class="m-auto w-[min(480px,calc(100vw-32px))] rounded-[20px] bg-panel p-0 text-ink shadow-[0_24px_60px_rgba(24,32,27,0.24)] backdrop:bg-[rgba(24,32,27,0.45)]"
  oncancel={(e) => {
    e.preventDefault()
    close(false)
  }}
>
  {#if code}
    <div class="flex flex-col gap-3 p-6">
      <h2 id="recovery-title" class="text-lg leading-snug font-bold">Your recovery code</h2>
      <p class="leading-normal text-ink-2">
        Write it down and keep it somewhere safe. If you forget your password, this code in the
        Budgie app brings your encrypted messages back. It is shown only now.
      </p>
      <code class="self-center font-mono text-lg font-bold tracking-wide select-all">{code}</code>
      <div class="flex flex-wrap justify-end gap-2 pt-3">
        <button class="btn" onclick={() => close(false)}>Cancel</button>
        <button class="btn btn-primary" onclick={() => close(true)}>I saved it</button>
      </div>
    </div>
  {/if}
</dialog>
