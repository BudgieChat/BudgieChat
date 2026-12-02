<script lang="ts">
  import Icon from '../components/Icon.svelte'
  import PageHeader from '../components/PageHeader.svelte'
  import PageProblem from '../components/PageProblem.svelte'
  import Problem from '../components/Problem.svelte'
  import Rendered from '../components/Rendered.svelte'
  import { api, errorText, type MessageInfo, type Reminder } from '../lib/api'
  import { plainOf, wasEncrypted } from '../lib/e2e.svelte'
  import { formatTime, parse } from '@budgiechat/core'
  import { channelPath } from '../lib/route'
  import { app, channelTitle, nameOf } from '../lib/state.svelte'

  // Reminders I set on messages. Open is pending and sent ones, done the last 100 closed.
  let tab = $state<'open' | 'done'>('open')
  let list = $state<Reminder[]>([])
  // the message of each reminder; null when it is gone or I cannot read it now
  let infos = $state<Record<string, MessageInfo | null>>({})
  let busy = $state(false)
  let error = $state('')
  // only the last load lands: a quick tab switch must not show the other tab's list
  let seq = 0

  async function load() {
    const n = ++seq
    busy = true
    error = ''
    try {
      const got = (await api<{ reminders: Reminder[] }>('GET', `/reminders?state=${tab}`)).reminders
      if (n !== seq) return
      list = got
      for (const r of list) if (!(r.message_id in infos)) fetchInfo(r.message_id)
    } catch (e) {
      if (n !== seq) return
      error = errorText(e)
    }
    busy = false
  }

  async function fetchInfo(id: string) {
    try {
      infos[id] = await api<MessageInfo>('GET', `/messages/${id}`)
    } catch {
      infos[id] = null
    }
  }

  $effect(() => {
    void tab
    load()
  })

  async function act(method: string, path: string) {
    try {
      await api(method, path)
      await load()
    } catch (e) {
      error = errorText(e)
    }
  }

  function where(i: MessageInfo): string {
    const ch = i.channel ?? app.channels[i.message.channel_id]
    const name = ch ? channelTitle(ch) : 'a channel'
    return i.message.parent_id ? `in a thread in ${name}` : `in ${name}`
  }

  function textOf(i: MessageInfo): string | null {
    const p = plainOf(i.message)
    return typeof p === 'object' ? p.body : null
  }

  // a message with only files has no text; its file names stand in
  function filesOf(i: MessageInfo): string {
    const p = plainOf(i.message)
    const files = i.message.e2e ? (typeof p === 'object' ? (p.files ?? []) : []) : i.message.files
    return files.map((f) => f.name).join(', ')
  }

  // the same checks the message view warns about: an old text shown again, a key
  // not compared yet, or plain text in an encrypted dm
  function unverified(i: MessageInfo): boolean {
    const p = plainOf(i.message)
    if (typeof p !== 'object') return false
    const plainInEncrypted =
      !i.message.e2e && wasEncrypted(i.channel ?? app.channels[i.message.channel_id])
    return !!p.late || !!p.unchecked || plainInEncrypted
  }
</script>

<div class="flex-1 overflow-y-auto">
  <PageHeader title="Reminders" sub="Budgie posts them in your direct message with it" />
  <div class="mx-auto flex max-w-[820px] flex-col gap-4 px-6 py-5 max-md:px-3">
    <div class="inline-flex gap-1 self-start rounded-[14px] bg-hover p-1" role="tablist">
      {#each [['open', 'Open'], ['done', 'Completed']] as [key, label] (key)}
        <button
          role="tab"
          aria-selected={tab === key}
          class={[
            'h-9 cursor-pointer rounded-[10px] px-[18px] text-[13px]',
            tab === key
              ? 'bg-white font-bold text-ink shadow-[0_1px_3px_rgba(24,32,27,0.12)]'
              : 'font-semibold text-ink-2 hover:bg-white/60',
          ]}
          onclick={() => {
            if (tab !== key) list = []
            tab = key as 'open' | 'done'
          }}>{label}</button
        >
      {/each}
    </div>
    {#if error && !list.length}
      <PageProblem text={error} onretry={load} />
    {:else if error}
      <Problem text={error} />
    {/if}

    {#if !busy && !list.length && !error}
      <p class="py-4 text-center text-ink-2">
        {tab === 'open'
          ? 'No reminders. Pick “Remind me” in a message’s menu.'
          : 'Nothing completed yet.'}
      </p>
    {/if}
    <ul class="flex flex-col gap-2.5">
      {#each list as r (r.id)}
        {@const info = infos[r.message_id]}
        <li class="flex gap-3 rounded-[18px] border border-line bg-white px-3.5 py-2.5">
          <Icon name="alarm" class="mt-1 shrink-0 text-ink-2" />
          <div class="flex min-w-0 flex-1 flex-col gap-1">
            <div class="flex flex-wrap items-baseline gap-x-2.5">
              <span class="text-sm font-bold">
                {r.state === 'pending'
                  ? formatTime(r.remind_at)
                  : r.state === 'sent'
                    ? 'Due'
                    : 'Done'}
              </span>
              {#if info}
                <span class="text-xs text-ink-2">{nameOf(info.message.user_id)} {where(info)}</span>
              {/if}
            </div>
            {#if info === null}
              <p class="text-sm text-meta">Message unavailable.</p>
            {:else if info}
              {@const text = textOf(info)}
              <a
                class="text-ink hover:underline"
                href={channelPath(info.message.channel_id, info.message.parent_id)}
              >
                {#if info.message.deleted}
                  <span class="text-sm text-meta">This message was deleted.</span>
                {:else if text}
                  <Rendered blocks={parse(text)} inLink />
                {:else if text === ''}
                  <span class="text-sm"
                    >{filesOf(info) ? `Files: ${filesOf(info)}` : 'Open the message'}</span
                  >
                {:else}
                  <span class="text-sm text-meta">Encrypted message</span>
                {/if}
              </a>
              {#if !info.message.deleted && unverified(info)}
                <p class="flex items-center gap-1.5 text-xs text-meta">
                  <Icon name="shield" size={12} />Not verified. Open the message to see why.
                </p>
              {/if}
            {/if}
          </div>
          <div class="flex shrink-0 items-start gap-1.5">
            {#if r.state !== 'done'}
              <button class="btn" onclick={() => act('POST', `/reminders/${r.id}/done`)}
                >Mark done</button
              >
              <button class="btn" onclick={() => act('DELETE', `/reminders/${r.id}`)}>Cancel</button
              >
            {:else}
              <button class="btn" onclick={() => act('DELETE', `/reminders/${r.id}`)}>Delete</button
              >
            {/if}
          </div>
        </li>
      {/each}
    </ul>
  </div>
</div>
