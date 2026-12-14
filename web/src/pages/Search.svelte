<script lang="ts">
  import Avatar from '../components/Avatar.svelte'
  import Icon from '../components/Icon.svelte'
  import PageHeader from '../components/PageHeader.svelte'
  import Rendered from '../components/Rendered.svelte'
  import { parse, formatTime } from '@budgiechat/core'
  import Problem from '../components/Problem.svelte'
  import { api, errorText, type Message } from '../lib/api'
  import { channelPath } from '../lib/route'
  import { navigate, router } from '../lib/router.svelte'
  import { searchable } from '../lib/e2e.svelte'
  import { app, channelTitle, nameOf } from '../lib/state.svelte'

  // Searches the channels I am in, newest first, 50 a page.
  let q = $state('')
  let searched = $state('')
  let results = $state<Message[]>([])
  let hasMore = $state(false)
  // checked on every draw: a channel can turn out to be an encrypted dm later
  const shown = $derived(results.filter(searchable))
  let busy = $state(false)
  let error = $state('')

  async function fetchPage(before?: string) {
    busy = true
    error = ''
    try {
      const params = new URLSearchParams({ q: searched })
      if (before) params.set('before', before)
      const res = await api<{ messages: Message[]; has_more: boolean }>('GET', `/search?${params}`)
      results = before ? [...results, ...res.messages] : res.messages
      hasMore = res.has_more
    } catch (e) {
      error = errorText(e)
    }
    busy = false
  }

  // the words live in the address (?q=), so the channel header can open a search
  $effect(() => {
    const words = new URLSearchParams(router.search).get('q')?.trim() ?? ''
    if (!words || words === searched) return
    q = words
    searched = words
    results = []
    fetchPage()
  })

  function submit(e: SubmitEvent) {
    e.preventDefault()
    const words = q.trim()
    if (words) navigate(`/search?q=${encodeURIComponent(words)}`)
  }

  function where(m: Message): string {
    const ch = app.channels[m.channel_id]
    const name = ch ? channelTitle(ch) : 'a channel'
    return m.parent_id ? `in a thread in ${name}` : `in ${name}`
  }
</script>

<div class="flex-1 overflow-y-auto">
  <PageHeader
    title="Search"
    sub="Messages in the channels you are in. Encrypted direct messages are not searched."
  />
  <div class="mx-auto flex max-w-[820px] flex-col gap-4 px-6 py-5 max-md:px-3">
    <form role="search" class="flex gap-2" onsubmit={submit}>
      <label class="sr-only" for="search-words">Words to find</label>
      <input
        id="search-words"
        class="input"
        type="search"
        placeholder="Words to find"
        bind:value={q}
      />
      <button class="btn btn-primary h-11 px-5" disabled={busy}
        ><Icon name="search" size={18} />Search</button
      >
    </form>
    {#if error}<Problem text={error} />{/if}

    {#if searched && !busy && !shown.length && !hasMore && !error}
      <p class="py-4 text-center text-ink-2">No messages found.</p>
    {/if}
    <ul class="flex flex-col gap-2.5">
      {#each shown as m (m.id)}
        <li>
          <a
            href={channelPath(m.channel_id, m.parent_id)}
            class="flex gap-3 rounded-[18px] border border-line bg-white px-3.5 py-2.5 text-ink hover:border-edge hover:bg-panel"
          >
            <Avatar userId={m.user_id} />
            <div class="flex min-w-0 flex-1 flex-col gap-1">
              <div class="flex flex-wrap items-baseline gap-x-2.5">
                <span class="text-sm font-bold">{nameOf(m.user_id)}</span>
                <span class="text-xs text-ink-2">{where(m)}</span>
                <span class="text-xs text-meta">{formatTime(m.created_at)}</span>
              </div>
              <Rendered blocks={parse(m.body)} inLink />
            </div>
          </a>
        </li>
      {/each}
    </ul>
    {#if hasMore}
      <button class="btn self-center" disabled={busy} onclick={() => fetchPage(results.at(-1)!.id)}>
        Show more
      </button>
    {/if}
  </div>
</div>
