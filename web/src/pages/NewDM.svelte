<script lang="ts">
  import Avatar from '../components/Avatar.svelte'
  import PageHeader from '../components/PageHeader.svelte'
  import Problem from '../components/Problem.svelte'
  import { errorText } from '../lib/api'
  import { client } from '../lib/client.svelte'
  import { channelPath } from '../lib/route'
  import { navigate } from '../lib/router.svelte'
  import { activeUsers, app } from '../lib/state.svelte'

  // A dm with one person, a group of up to dm.max_members (you included), or yourself.
  let chosen = $state<string[]>([])
  let error = $state('')

  const others = $derived(activeUsers().filter((u) => u.id !== app.me?.id))
  const max = $derived(app.me!.limits['dm.max_members'] - 1)

  async function open() {
    try {
      // core checks the members: the first sight of them, they never change after this
      const ch = await client.state.openDm(chosen)
      navigate(channelPath(ch.id))
    } catch (e) {
      // core's own check comes as a plain Error
      error = e instanceof Error && e.constructor === Error ? e.message : errorText(e)
    }
  }
</script>

<div class="flex-1 overflow-y-auto bg-panel">
  <PageHeader
    title="New message"
    sub="Choose up to {max} people. Choose nobody to write notes to yourself."
  />
  <div class="flex max-w-[720px] flex-col gap-4 px-6 py-6 max-md:px-4">
    <fieldset>
      <legend class="sr-only">People</legend>
      <ul class="flex flex-col">
        {#each others as u (u.id)}
          {@const on = chosen.includes(u.id)}
          <li>
            <label
              class={[
                'flex min-h-12 cursor-pointer items-center gap-3 rounded-xl px-3 py-1.5',
                on ? 'bg-mine' : 'hover:bg-hover',
              ]}
            >
              <input
                type="checkbox"
                class="size-5 accent-accent"
                value={u.id}
                bind:group={chosen}
                disabled={!on && chosen.length >= max}
              />
              <Avatar userId={u.id} size="sm" presence />
              <span class="font-semibold">{u.display_name}</span>
              <span class="truncate text-[13px] text-ink-2">{u.email}</span>
            </label>
          </li>
        {/each}
      </ul>
    </fieldset>
    <div>
      <button class="btn btn-primary" onclick={open}>
        {chosen.length ? 'Open the conversation' : 'Open notes to yourself'}
      </button>
    </div>
    {#if error}<Problem text={error} />{/if}
  </div>
</div>
