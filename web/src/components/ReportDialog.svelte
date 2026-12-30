<script lang="ts">
  import { errorText, type ReportReason } from '../lib/api'
  import { client } from '../lib/client.svelte'
  import { REASONS, reporting } from '../lib/report.svelte'
  import { nameOf } from '../lib/state.svelte'
  import Problem from './Problem.svelte'

  let dialog: HTMLDialogElement
  let reason = $state<ReportReason>('spam')
  let note = $state('')
  let busy = $state(false)
  let error = $state('')
  let sent = $state('')
  const subject = $derived(reporting.current)

  $effect(() => {
    if (!subject || dialog.open) return
    reason = 'spam'
    note = error = sent = ''
    dialog.showModal()
  })

  function close() {
    reporting.current = null
    if (dialog.open) dialog.close()
  }

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    const about = subject!
    busy = true
    error = ''
    try {
      const body = { reason, note: note.trim() }
      const { created } = about.message_id
        ? await client.api.reportMessage(about.message_id, { ...body, text: about.sealed })
        : await client.api.reportUser(about.user_id, body)
      sent = created
        ? 'Report sent. The admins of this workspace review it.'
        : 'You already reported this. The admins have it.'
    } catch (err) {
      error = errorText(err)
    }
    busy = false
  }
</script>

<dialog
  bind:this={dialog}
  aria-labelledby="report-title"
  class="m-auto w-[min(440px,calc(100vw-32px))] rounded-[20px] bg-panel p-0 text-ink shadow-[0_24px_60px_rgba(24,32,27,0.24)] backdrop:bg-[rgba(24,32,27,0.45)]"
  oncancel={(e) => {
    e.preventDefault()
    close()
  }}
  onclick={(e) => e.target === dialog && close()}
>
  {#if subject}
    <form class="flex flex-col gap-3.5 p-6" onsubmit={submit}>
      <h2 id="report-title" class="text-lg leading-snug font-bold">
        {subject.message_id ? 'Report this message' : `Report ${nameOf(subject.user_id)}`}
      </h2>
      {#if sent}
        <Problem text={sent} done />
        <div class="flex justify-end pt-2.5">
          <button type="button" class="btn" onclick={close}>Close</button>
        </div>
      {:else}
        <p class="text-sm text-ink-2">
          The admins of this workspace see the report and your name.
          {nameOf(subject.user_id)} does not.
        </p>
        <fieldset class="flex flex-col gap-2">
          <legend class="pb-1.5 text-[13px] font-semibold">Reason</legend>
          {#each REASONS as [value, label] (value)}
            <label class="flex items-center gap-2 text-sm">
              <input type="radio" name="reason" {value} bind:group={reason} />
              {label}
            </label>
          {/each}
        </fieldset>
        <div class="flex flex-col gap-1.5">
          <label for="report-note" class="text-[13px] font-semibold"
            >Note <span class="font-normal text-ink-2">(optional)</span></label
          >
          <textarea
            id="report-note"
            class="input resize-y"
            rows="2"
            maxlength="1000"
            bind:value={note}></textarea>
        </div>
        {#if subject.sealed !== undefined}
          <p class="rounded-[14px] bg-mention-bg p-3.5 text-sm">
            This message is end-to-end encrypted. If you report it, <strong
              >the admins get the text of this one message</strong
            >. The rest of the conversation stays private.
          </p>
        {/if}
        {#if error}<Problem text={error} />{/if}
        <div class="flex flex-wrap justify-end gap-2 pt-2.5">
          <button type="button" class="btn" onclick={close}>Cancel</button>
          <button class="btn btn-primary" disabled={busy}
            >{busy ? 'Sending…' : 'Send report'}</button
          >
        </div>
      {/if}
    </form>
  {/if}
</dialog>
