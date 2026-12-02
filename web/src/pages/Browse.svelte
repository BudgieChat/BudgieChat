<script lang="ts">
  import Icon from '../components/Icon.svelte'
  import PageHeader from '../components/PageHeader.svelte'
  import PageProblem from '../components/PageProblem.svelte'
  import Problem from '../components/Problem.svelte'
  import { errorText, type PublicChannel } from '../lib/api'
  import { client } from '../lib/client.svelte'
  import { channelPath } from '../lib/route'
  import { navigate } from '../lib/router.svelte'

  let list = $state<PublicChannel[]>()
  let name = $state('')
  let kind = $state<'public' | 'private'>('public')
  let loadError = $state('')
  let joinError = $state('')
  let createError = $state('')

  function load() {
    loadError = ''
    client.state
      .browse()
      .then((channels) => (list = channels))
      .catch((e) => (loadError = errorText(e)))
  }
  $effect(load)

  async function join(id: string) {
    try {
      await client.state.joinChannel(id)
      navigate(channelPath(id))
    } catch (e) {
      joinError = errorText(e)
    }
  }

  async function create(e: SubmitEvent) {
    e.preventDefault()
    try {
      const ch = await client.state.createChannel(name, kind)
      navigate(channelPath(ch.id))
    } catch (err) {
      createError = errorText(err)
    }
  }
</script>

<div class="flex-1 overflow-y-auto bg-panel">
  <PageHeader title="Browse channels" />
  <div class="flex max-w-[720px] flex-col px-6 pb-8 max-md:px-4">
    <section class="border-b border-line py-6">
      <form class="flex flex-col gap-3" onsubmit={create}>
        <h2 class="text-lg font-bold">Create a channel</h2>
        <label class="sr-only" for="channel-name">Channel name</label>
        <input
          id="channel-name"
          class="input"
          placeholder="Name, like design-team"
          required
          maxlength="80"
          bind:value={name}
        />
        <fieldset class="flex flex-wrap gap-2">
          <legend class="sr-only">Who can join</legend>
          {#each [['public', 'hash', 'Public', 'everyone can find and join it'], ['private', 'lock', 'Private', 'only people you add']] as const as [value, icon, label, hint] (value)}
            <label
              class={[
                'flex min-h-12 flex-[1_1_240px] cursor-pointer items-center gap-3 rounded-[14px] border-[1.5px] px-3.5 py-2',
                kind === value ? 'border-accent bg-mine' : 'border-edge bg-white hover:bg-hover',
              ]}
            >
              <input type="radio" class="size-5 accent-accent" {value} bind:group={kind} />
              <Icon name={icon} size={18} class="text-ink-2" />
              <span class="flex flex-col">
                <span class="font-semibold">{label}</span>
                <span class="text-xs text-meta">{hint}</span>
              </span>
            </label>
          {/each}
        </fieldset>
        <div><button class="btn btn-primary">Create</button></div>
        {#if createError}<Problem text={createError} />{/if}
      </form>
    </section>

    <section class="flex flex-col gap-2 pt-6">
      <h2 class="mb-1 text-lg font-bold">Public channels</h2>
      {#if joinError}<Problem text={joinError} />{/if}
      {#if loadError}
        <PageProblem text={loadError} onretry={load} />
      {:else if !list}
        <p class="text-ink-2">Loading…</p>
      {:else if !list.length}
        <p class="text-ink-2">No public channels yet.</p>
      {/if}
      <ul class="flex flex-col">
        {#each list ?? [] as ch (ch.id)}
          <li class="flex min-h-12 items-center gap-3 border-b border-hover py-1.5 last:border-0">
            <Icon name="hash" size={18} class="text-meta" />
            <a
              class="flex-1 truncate text-[15px] font-semibold text-ink hover:underline"
              href={channelPath(ch.id)}>{ch.name}</a
            >
            {#if ch.joined}
              <span class="chip bg-hover text-ink-2">Joined</span>
            {:else}
              <button class="btn" onclick={() => join(ch.id)}>Join</button>
            {/if}
          </li>
        {/each}
      </ul>
    </section>
  </div>
</div>
