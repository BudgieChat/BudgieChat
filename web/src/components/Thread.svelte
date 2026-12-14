<script lang="ts">
  import { untrack } from 'svelte'
  import { errorText } from '../lib/api'
  import { rows } from '@budgiechat/core'
  import { client, s } from '../lib/client.svelte'
  import { app, openThread, pending, threads, viewKey } from '../lib/state.svelte'
  import CallPhone from './CallPhone.svelte'
  import Composer from './Composer.svelte'
  import DropZone from './DropZone.svelte'
  import Icon from './Icon.svelte'
  import Message from './Message.svelte'
  import PageProblem from './PageProblem.svelte'
  import PendingMessage from './PendingMessage.svelte'

  // A thread takes the whole stage; the back button goes to its channel.
  let {
    channelId,
    rootId,
    canWrite,
    channelName,
  }: { channelId: string; rootId: string; canWrite: boolean; channelName: string } = $props()

  // a thread kept for another channel is not this one's
  const thread = $derived(
    threads.get(rootId)?.root.channel_id === channelId ? threads.get(rootId) : undefined,
  )
  const unsent = $derived(pending.get(viewKey(channelId, rootId)) ?? [])
  let error = $state('')
  let composer: Composer | undefined = $state()

  const member = $derived(!!app.channels[channelId])
  $effect(() => {
    void [rootId, channelId]
    void member // tracked, so a join or leave loads again
    untrack(open)
  })

  function open() {
    error = ''
    openThread(rootId, channelId).catch((e) => (error = errorText(e)))
  }

  const replies = $derived(thread?.root.reply_count ?? 0)
  // no day labels in a thread; a new day still starts a new card
  const list = $derived(
    rows(thread?.replies ?? [], unsent, app.me!.id).filter(
      (r) => r.kind === 'msg' || r.kind === 'pending',
    ),
  )
  const canReply = $derived(!!thread && (s(), client.state.canReply(thread.root)))
</script>

<DropZone
  label="Thread"
  target="the thread"
  onfiles={canReply ? (files) => composer?.addFiles(files) : undefined}
>
  <header class="flex items-center gap-3.5 border-b border-line bg-panel py-3.5 pr-6 pl-4">
    <a
      class="btn-icon"
      href="/c/{channelId}"
      aria-label="Back to {channelName}"
      title="Back to {channelName}"><Icon name="back" /></a
    >
    <div class="flex min-w-0 flex-col">
      <h1 class="text-[22px] leading-tight font-bold tracking-tight">Thread</h1>
      <span class="truncate text-xs text-meta">
        in {channelName}{thread ? ` · ${replies === 1 ? '1 reply' : `${replies} replies`}` : ''}
      </span>
    </div>
  </header>

  <div class="flex flex-1 flex-col-reverse overflow-y-auto overscroll-y-contain">
    <div class="mx-auto flex w-full max-w-[820px] flex-col gap-1.5 px-6 pt-5 pb-2 max-md:px-3">
      {#if thread}
        <Message m={thread.root} {canWrite} inThread root />
        {#if thread.replies.length || unsent.length}
          <!-- a panel that tucks under the first message: gap 6 + 18 of its corner -->
          <div class="-mt-6 flex flex-col gap-1.5 rounded-b-[22px] bg-tile px-2 pt-[26px] pb-2">
            {#each list as r (r.key)}
              {#if r.kind === 'msg'}
                <Message m={r.m} {canWrite} inThread top={r.top} bottom={r.bottom} />
              {:else if r.kind === 'pending'}
                <PendingMessage p={r.p} top={r.top} bottom={r.bottom} />
              {/if}
            {/each}
          </div>
        {:else}
          <p class="py-3 pl-9 text-sm text-ink-2 max-md:pl-6">
            No replies yet.{canReply ? ' Write the first one below.' : ''}
          </p>
        {/if}
      {:else if error}
        <PageProblem text={error} onretry={open} />
      {:else}
        <p class="py-6 text-center text-ink-2">Loading…</p>
      {/if}
    </div>
  </div>

  <CallPhone class="px-3 pt-2" />
  {#if canReply}
    <Composer bind:this={composer} {channelId} {rootId} />
  {/if}
</DropZone>
