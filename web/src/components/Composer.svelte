<script lang="ts" module>
  // the row of format buttons; this browser remembers it
  const ROW_KEY = 'budgie.formatting'
  function readRow() {
    try {
      return localStorage.getItem(ROW_KEY) === '1'
    } catch {
      return false
    }
  }
  let rowOpen = $state(readRow())
  function toggleRow() {
    rowOpen = !rowOpen
    try {
      localStorage.setItem(ROW_KEY, rowOpen ? '1' : '0')
    } catch {
      // private mode: it stays as it is until the page reloads
    }
  }

  const MAC = /Mac|iPhone|iPad/.test(navigator.platform)
  const FORMATS: { mark: Mark; icon: IconName; name: string; key: string; gap?: boolean }[] = [
    { mark: 'bold', icon: 'bold', name: 'Bold', key: 'B' },
    { mark: 'italic', icon: 'italic', name: 'Italic', key: 'I' },
    { mark: 'strike', icon: 'strike', name: 'Strikethrough', key: 'Shift+X' },
    { mark: 'link', icon: 'link', name: 'Link', key: 'K', gap: true },
    { mark: 'code', icon: 'code', name: 'Code', key: 'E' },
    { mark: 'quote', icon: 'quote', name: 'Quote', key: 'Shift+9', gap: true },
    { mark: 'list', icon: 'list', name: 'List', key: 'Shift+8' },
    { mark: 'numbered', icon: 'list-ol', name: 'Numbered list', key: 'Shift+7' },
  ]
  const keyText = (key: string) => (MAC ? `⌘${key.replace('Shift+', '⇧')}` : `Ctrl+${key}`)
</script>

<script lang="ts">
  import { tick, untrack } from 'svelte'
  import { errorText, type FileInfo } from '../lib/api'
  import { client, s } from '../lib/client.svelte'
  import { DND_ICON_ON, dndOf, now, quietNow, whenText } from '../lib/dnd.svelte'
  import { alarming, blocked, encrypts, type SealedFile } from '../lib/e2e.svelte'
  import {
    clock,
    marksAt,
    toggleMark,
    type Mark,
    encodeMentions,
    mentionOptions,
    rowMention,
    mentionQuery,
    tooLong,
  } from '@budgiechat/core'
  import { shrinkImage } from '../lib/image'
  import {
    activeUsers,
    app,
    channelTitle,
    nameOf,
    send,
    typing,
    viewKey,
  } from '../lib/state.svelte'
  import Avatar from './Avatar.svelte'
  import Icon, { type IconName } from './Icon.svelte'
  import Problem from './Problem.svelte'

  let { channelId, rootId }: { channelId: string; rootId?: string } = $props()

  interface Upload {
    key: number
    name: string
    file?: FileInfo // set when the upload is done
    sealed?: SealedFile // the real name and the key of a file encrypted before upload
    error?: string
  }

  const key = $derived(viewKey(channelId, rootId))
  const limits = $derived(app.me!.limits)
  // the parent keys this component per view; drafts stay when you switch channels
  let text = $state(untrack(() => client.state.draft(channelId, rootId)))
  let uploads = $state<Upload[]>([])
  let error = $state('')
  let mention = $state<{ start: number; query: string } | null>(null)
  let selected = $state(0)
  // inside an if: an encrypted dm this device cannot write to has no box
  let textarea = $state<HTMLTextAreaElement>()
  let picker = $state<HTMLInputElement>()
  let nextKey = 0

  $effect(() => {
    client.state.setDraft(channelId, rootId, text)
  })

  // the box grows with the text, up to its max height
  $effect(() => {
    void text
    if (!textarea) return
    textarea.style.height = 'auto'
    textarea.style.height = textarea.scrollHeight + 'px'
  })

  const uploading = $derived(uploads.some((u) => !u.file && !u.error))
  // an encrypted dm this device cannot write to, or a key that changed after it was checked
  const stop = $derived(blocked(app.channels[channelId]))
  const length = $derived([...text].length)
  const typers = $derived((typing.get(key) ?? []).map(nameOf))

  // the @ popup: see mentionRows
  const options = $derived(mention ? mentionOptions(s(), mention.query) : [])
  const scope = $derived(app.channels[channelId])

  // --- do not disturb of the people here; only a dm can notify anyway ---
  const quiet = $derived((s(), client.state.quietMembers(scope, now())))
  let urgent = $state(false)
  // one notify anyway per conversation in 5 minutes
  const urgentWait = $derived((now(), s(), client.state.urgentWait(channelId)))
  const quietText = $derived.by(() => {
    const names = quiet.map(nameOf)
    if (urgent) {
      return names.length === 1
        ? `${names[0]} will get a notification for this message.`
        : 'They will get a notification for this message.'
    }
    if (names.length === 2) return `${names[0]} and ${names[1]} have do not disturb on.`
    if (names.length > 2) return `${names.length} people have do not disturb on.`
    const d = dndOf(quiet[0])
    if (!d) return ''
    if (d.focus) {
      const at = d.until && d.until <= d.phaseEnd! ? d.until : d.phaseEnd!
      return `${names[0]} is focusing. They will see this at their break, ${clock(at.toISOString())}.`
    }
    const until = d.until ? ` until ${whenText(d.until)}` : ''
    return `${names[0]} has do not disturb on${until}. They will not get a notification.`
  })

  // --- format buttons and keys ---
  let lit = $state<Set<Mark>>(new Set())

  function readMarks() {
    if (textarea) lit = marksAt(text, textarea.selectionStart, textarea.selectionEnd)
  }

  $effect(() => {
    if (!rowOpen) return
    const onChange = () => {
      if (document.activeElement === textarea) readMarks()
    }
    document.addEventListener('selectionchange', onChange)
    return () => document.removeEventListener('selectionchange', onChange)
  })

  function format(mark: Mark) {
    const ta = textarea!
    const edit = toggleMark(text, ta.selectionStart, ta.selectionEnd, mark)
    ta.focus()
    ta.select()
    // this way the browser's undo still works
    if (!document.execCommand('insertText', false, edit.text)) {
      ta.value = text = edit.text
    }
    ta.setSelectionRange(edit.start, edit.end)
    readMarks()
  }

  // false when the key is not a format key
  function formatKey(e: KeyboardEvent): boolean {
    if (!(MAC ? e.metaKey : e.ctrlKey) || e.altKey) return false
    // digits by place: Shift changes what they type on other keyboards
    const key = e.code.startsWith('Digit') ? e.code.slice(5) : e.key.toUpperCase()
    const f = FORMATS.find((x) => x.key === (e.shiftKey ? 'Shift+' : '') + key)
    if (!f) return false
    e.preventDefault()
    format(f.mark)
    return true
  }
  const where = $derived(scope && scope.kind !== 'dm' ? '#' + scope.name : 'this conversation')

  function onInput() {
    client.socket.sendTyping(channelId, rootId)
    const before = text.slice(0, textarea!.selectionStart)
    mention = mentionQuery(before)
    selected = 0
  }

  async function pick(name: string) {
    const end = textarea!.selectionStart
    const insert = `@${name} `
    text = text.slice(0, mention!.start) + insert + text.slice(end)
    const caret = mention!.start + insert.length
    mention = null
    await tick()
    textarea!.focus()
    textarea!.setSelectionRange(caret, caret)
  }

  function onKeydown(e: KeyboardEvent) {
    if (formatKey(e)) return
    if (options.length) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault()
        const step = e.key === 'ArrowDown' ? 1 : options.length - 1
        selected = (selected + step) % options.length
        return
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        e.preventDefault()
        pick(rowMention(options[selected]))
        return
      }
      if (e.key === 'Escape') {
        mention = null
        return
      }
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault()
      submit()
    }
  }

  function submit() {
    if (uploading) {
      error = 'Wait for the files to finish uploading.'
      return
    }
    if (uploads.some((u) => u.error)) {
      error = 'Remove the files that could not be uploaded.'
      return
    }
    const body = encodeMentions(text.trim(), activeUsers())
    const files = uploads.flatMap((u) => (u.file ? [{ ...u.file, sealed: u.sealed }] : []))
    if (!body && !files.length) return
    if (tooLong(s(), body)) {
      error = `A message can be ${limits['message.max_chars']} characters at most.`
      return
    }
    const notifyAnyway = urgent && quiet.length > 0
    urgent = false
    lit = new Set()
    send(channelId, rootId ?? null, body, files, notifyAnyway)
    text = ''
    uploads = []
    error = ''
    mention = null
  }

  // addFiles uploads files right away; the message sends their ids. Photos are
  // made smaller first, as the server asks.
  export function addFiles(list: FileList | File[]) {
    const files = [...list]
    const max = limits['upload.max_files_per_message']
    if (uploads.length + files.length > max) {
      error = `You can attach ${max} files to a message.`
      return
    }
    error = ''
    for (const f of files) upload(f)
  }

  async function upload(original: File) {
    uploads.push({ key: nextKey++, name: original.name })
    const u = uploads.at(-1)!
    // a drop works while the composer is closed: nothing goes up where nothing can be sent
    const why = blocked(app.channels[channelId])
    if (why) {
      u.error = why
      return
    }
    const file = await shrinkImage(original, limits['upload.image_max_px'])
    try {
      // core checks the size and what blocks writing; in an encrypted dm the server
      // gets only an encrypted blob
      const r = await client.state.upload(channelId, {
        name: file.name,
        mime: file.type,
        size: file.size,
        data: file,
        bytes: async () => new Uint8Array(await file.arrayBuffer()),
      })
      u.file = r.file
      u.sealed = r.sealed
    } catch (e) {
      // core says what blocks the upload in a plain Error
      u.error = e instanceof Error && e.constructor === Error ? e.message : errorText(e)
    }
  }

  function onPaste(e: ClipboardEvent) {
    if (!e.clipboardData?.files.length) return
    // a spreadsheet cell comes as text and a picture of it: the text wins
    if (e.clipboardData.getData('text/plain')) return
    e.preventDefault()
    addFiles(e.clipboardData.files)
  }
</script>

<div class="px-6 pt-2 pb-4 max-md:px-3 max-md:pb-3 @max-[480px]:px-3">
  <div class="relative mx-auto flex max-w-[772px] flex-col gap-2">
    {#if stop}
      <p class={alarming(stop) ? 'alarm-card' : 'check-card'} role="status">
        <Icon
          name={alarming(stop) ? 'shield' : 'lock'}
          size={18}
          class={alarming(stop) ? 'text-error-text' : 'text-accent'}
        /><span class="flex-[1_1_260px]">{stop}</span>
      </p>
    {:else}
      {#if options.length}
        <ul
          class="absolute bottom-full left-0 mb-1 flex w-[380px] max-w-full flex-col gap-0.5 rounded-[18px] border border-edge bg-white p-1.5 shadow-[0_14px_32px_rgba(24,32,27,0.16)]"
          role="listbox"
          aria-label="People to mention"
        >
          {#each options as o, i (o.id || o.name)}
            <li role="option" aria-selected={i === selected}>
              <button
                class={[
                  'flex h-10 w-full cursor-pointer items-center gap-3 rounded-xl px-2.5 text-left text-sm',
                  i === selected ? 'bg-accent/12 font-bold' : 'hover:bg-hover',
                ]}
                onmousedown={(e) => {
                  e.preventDefault() // keep the textarea focused
                  pick(rowMention(o))
                }}
              >
                {#if o.id}
                  <Avatar userId={o.id} size="sm" />
                {:else}
                  <span
                    class="flex size-7 items-center justify-center rounded-lg bg-hover text-[13px] font-bold"
                    aria-hidden="true">@</span
                  >
                {/if}
                <span class="flex min-w-0 flex-1 items-baseline gap-1.5">
                  <span class="min-w-0 truncate">{o.id ? o.name : '@' + o.name}</span>
                  {#if o.nick}<span class="shrink-0 text-[13px] font-normal text-meta"
                      >@{o.nick}</span
                    >{/if}
                </span>
                <span class="flex items-center gap-1.5 text-xs font-normal text-meta">
                  {#if !o.id}
                    {o.name === 'here' ? 'everyone online' : `everyone in ${where}`}
                  {:else if quietNow(o.id)}
                    {@const until = dndOf(o.id)?.until}
                    <Icon name={DND_ICON_ON} size={12} class="text-new-ink" />
                    {until ? `until ${whenText(until)}` : 'do not disturb'}
                  {:else if i === selected}Enter{/if}
                </span>
              </button>
            </li>
          {/each}
        </ul>
      {/if}

      {#if uploads.length}
        <ul class="flex flex-wrap gap-2">
          {#each uploads as u (u.key)}
            <li
              class={[
                'flex h-10 items-center gap-2 rounded-xl border bg-white py-0.5 pr-0.5 pl-3',
                u.error ? 'border-error' : 'border-edge',
              ]}
            >
              <Icon name="file" size={18} class="text-ink-2" />
              <span class="max-w-56 truncate text-[13px]">{u.name}</span>
              <span class={['text-xs', u.error ? 'font-bold text-error-text' : 'text-meta']}>
                {u.error ?? (u.file ? 'ready' : 'uploading…')}
              </span>
              <button
                class="btn-ghost"
                aria-label="Remove {u.name}"
                title="Remove"
                onclick={() => (uploads = uploads.filter((x) => x.key !== u.key))}
                ><Icon name="x" size={18} /></button
              >
            </li>
          {/each}
        </ul>
      {/if}

      {#if typers.length}
        <span class="self-start rounded-full bg-desk px-3 py-1 text-xs text-ink-2">
          {#if typers.length === 1}{typers[0]} is typing…
          {:else if typers.length === 2}{typers[0]} and {typers[1]} are typing…
          {:else}Several people are typing…{/if}
        </span>
      {/if}

      {#if quiet.length}
        <div
          class="flex min-h-9 flex-wrap items-center gap-2 pl-2 text-[13px] leading-snug text-ink-2"
        >
          <Icon name={DND_ICON_ON} size={14} class="text-new-ink" />
          <span class="min-w-0 flex-[1_1_220px]">{quietText}</span>
          {#if urgentWait}
            <button class="btn h-9 gap-1.5 px-3" disabled>
              <Icon name="bell" size={16} />Again in {urgentWait} min
            </button>
          {:else}
            <button
              class={['btn h-9 gap-1.5 px-3', urgent && 'btn-primary']}
              aria-pressed={urgent}
              onclick={() => (urgent = !urgent)}
            >
              <Icon name={urgent ? 'bell-fill' : 'bell'} size={16} />
              {urgent ? 'Notifying' : 'Notify anyway'}
            </button>
          {/if}
        </div>
      {/if}

      <div
        class="flex flex-col gap-1.5 rounded-[22px] border-[1.5px] border-field bg-white p-2 shadow-[0_10px_28px_rgba(24,32,27,0.08)] focus-within:border-accent focus-within:ring-4 focus-within:ring-accent/14"
      >
        {#if rowOpen}
          <div
            role="toolbar"
            aria-label="Format"
            class="flex items-center gap-0.5 overflow-x-auto px-0.5 pb-1 [scrollbar-width:none]"
          >
            {#each FORMATS as f (f.mark)}
              {#if f.gap}<span aria-hidden="true" class="mx-1 h-[22px] w-px shrink-0 bg-line"
                ></span>{/if}
              <button
                class={['btn-ghost max-md:size-10', lit.has(f.mark) && 'bg-accent/12 text-accent']}
                aria-label={f.name}
                aria-pressed={lit.has(f.mark)}
                title="{f.name} ({keyText(f.key)})"
                onmousedown={(e) => e.preventDefault()}
                onclick={() => format(f.mark)}><Icon name={f.icon} size={18} /></button
              >
            {/each}
          </div>
        {/if}
        <div class="flex items-end gap-2">
          <button
            class="btn-ghost size-10 rounded-[14px] text-ink-2"
            aria-label="Attach files"
            title="Attach files"
            onclick={() => picker!.click()}><Icon name="clip" size={22} /></button
          >
          <button
            class={[
              'btn-ghost size-10 rounded-[14px] text-[15px] font-bold tracking-tight',
              rowOpen ? 'bg-accent/12 text-accent' : 'text-ink-2',
            ]}
            aria-label="Formatting"
            aria-pressed={rowOpen}
            title={rowOpen ? 'Hide formatting' : 'Show formatting'}
            onclick={toggleRow}>Aa</button
          >
          <input
            bind:this={picker}
            type="file"
            multiple
            hidden
            onchange={(e) => {
              addFiles(e.currentTarget.files!)
              e.currentTarget.value = ''
            }}
          />
          <label class="sr-only" for="composer-{key}"
            >{rootId ? 'Reply in the thread' : 'Message'}</label
          >
          <textarea
            id="composer-{key}"
            bind:this={textarea}
            bind:value={text}
            class="max-h-60 min-h-10 min-w-0 flex-1 resize-none border-0 bg-transparent px-1 py-2 text-base leading-6 md:text-sm text-ink placeholder:text-meta focus:outline-none focus-visible:outline-none"
            rows="1"
            placeholder={rootId
              ? 'Reply in the thread'
              : scope
                ? `Message ${channelTitle(scope)}`
                : 'Write a message'}
            oninput={onInput}
            onkeydown={onKeydown}
            onpaste={onPaste}></textarea>
          <button
            class="btn btn-primary h-10 rounded-[14px] px-[18px] max-md:w-11 max-md:px-0"
            disabled={uploading}
            onclick={submit}
          >
            <Icon name="send" size={18} /><span class="max-md:sr-only"
              >{rootId ? 'Reply' : 'Send'}</span
            >
          </button>
        </div>
      </div>

      <div class="flex items-center gap-3 text-xs text-meta">
        {#if app.channels[channelId]?.kind === 'dm'}
          {#if encrypts(app.channels[channelId])}
            <span class="flex items-center gap-1"><Icon name="lock" size={12} />Encrypted</span>
          {:else}
            <span class="flex items-center gap-1"
              ><Icon name="unlock" size={12} />Not encrypted: server admins can read this</span
            >
          {/if}
        {/if}
        {#if length > limits['message.max_chars'] * 0.9}
          <span>{length} / {limits['message.max_chars']}</span>
        {/if}
        <span class="ml-auto max-md:hidden">Enter to send · Shift+Enter for a new line</span>
      </div>
      {#if error}<Problem text={error} />{/if}
    {/if}
  </div>
</div>
