<script lang="ts">
  import { ask } from '../lib/confirm.svelte'
  import Avatar from '../components/Avatar.svelte'
  import Icon from '../components/Icon.svelte'
  import PageHeader from '../components/PageHeader.svelte'
  import Problem from '../components/Problem.svelte'
  import { errorText, type NotifyLevel } from '../lib/api'
  import { client, s } from '../lib/client.svelte'
  import { memberIds } from '@budgiechat/core'
  import { isVerified, myKey, securityCode, verifyCode } from '../lib/e2e.svelte'
  import { navigate } from '../lib/router.svelte'
  import { activeUsers, app, channelTitle, loadMembers, members, nameOf } from '../lib/state.svelte'

  let { id }: { id: string } = $props()

  const ch = $derived(app.channels[id])
  const kept = $derived(Object.hasOwn(s().e2e.dms, id))
  const list = $derived(
    // a dm's people as this device keeps them, not as the server lists them
    (ch?.kind === 'dm' || kept ? memberIds(s(), ch) : members.get(id))
      ?.slice()
      .sort((a, b) => nameOf(a).localeCompare(nameOf(b))),
  )
  // the other people of a dm whose codes can be compared
  const coded = $derived(
    ch?.kind === 'dm' && myKey()
      ? memberIds(s(), ch).filter((u) => u !== app.me?.id && app.users[u]?.key)
      : [],
  )
  // the codes are worked out again only when a key or a check changes
  const keysNow = $derived(JSON.stringify([s().e2e.pins, s().e2e.pending, myKey()?.kid]))
  const codeOf = (uid: string) => (void keysNow, securityCode(uid))
  const addable = $derived(activeUsers().filter((u) => !list?.includes(u.id)))
  let adding = $state('')
  // what failed shows in the section it belongs to
  type Part = 'notify' | 'members' | 'codes' | 'leave'
  let problem = $state<{ part: Part; text: string } | null>(null)

  // dms list their members on the channel; channels ask for them
  const isRoom = $derived(!!ch && ch.kind !== 'dm')
  $effect(() => {
    if (!isRoom) return
    loadMembers(id).catch((e) => (problem = { part: 'members', text: errorText(e) }))
  })

  async function run(part: Part, action: () => Promise<void>) {
    problem = null
    try {
      await action()
    } catch (e) {
      problem = { part, text: errorText(e) }
    }
  }

  const setPrefs = (prefs: { notify_level?: NotifyLevel; muted?: boolean }) =>
    run('notify', async () => void (await client.state.setPrefs(id, prefs)))

  // member events update the list
  const add = () =>
    run('members', async () => {
      await client.state.addMember(id, adding)
      adding = ''
    })

  const remove = (userId: string) =>
    run('members', async () => {
      const back =
        ch.kind === 'public'
          ? 'They can join again from Browse channels.'
          : 'Only a member can add them back.'
      if (!(await ask(`Remove ${nameOf(userId)} from ${channelTitle(ch)}?`, back, 'Remove'))) return
      await client.state.removeMember(id, userId)
    })

  const leave = () =>
    run('leave', async () => {
      const back =
        ch.kind === 'public'
          ? 'You can join again from Browse channels.'
          : 'Only a member can add you back.'
      if (!(await ask(`Leave ${channelTitle(ch)}?`, back, 'Leave'))) return
      await client.state.leaveChannel(id)
      navigate('/')
    })
</script>

<div class="flex-1 overflow-y-auto bg-panel">
  {#if !ch}
    <PageHeader title="Channel settings" />
    <p class="p-6">
      You are not in this channel. <a class="link" href="/browse">Browse channels</a>
    </p>
  {:else}
    <PageHeader
      title={channelTitle(ch)}
      sub="Settings"
      back="/c/{id}"
      backLabel="Back to {channelTitle(ch)}"
    />
    <div class="flex max-w-[720px] flex-col px-6 pb-8 max-md:px-4">
      <section class="flex flex-col gap-3 border-b border-line py-6">
        <h2 class="text-lg font-bold">Notifications</h2>
        <div class="flex flex-col gap-1.5">
          <label for="notify-level" class="text-[13px] font-semibold">Notify me about</label>
          <select
            id="notify-level"
            class="input max-w-80"
            value={ch.notify_level}
            onchange={(e) => setPrefs({ notify_level: e.currentTarget.value as NotifyLevel })}
          >
            <option value="all">Every message</option>
            <option value="mentions">Mentions only</option>
            <option value="none">Nothing</option>
          </select>
        </div>
        <label class="flex min-h-10 cursor-pointer items-center gap-3">
          <input
            type="checkbox"
            class="size-5 accent-accent"
            checked={ch.muted}
            onchange={(e) => setPrefs({ muted: e.currentTarget.checked })}
          />
          <Icon name="bell-off" size={18} class="text-ink-2" />
          <span>Mute: no notifications and no count in the badge</span>
        </label>
        {#if problem?.part === 'notify'}<Problem text={problem.text} />{/if}
      </section>

      <section class="flex flex-col gap-3 border-b border-line py-6">
        <h2 class="text-lg font-bold">Members {list ? `(${list.length})` : ''}</h2>
        {#if ch.kind !== 'dm'}
          <div class="flex flex-wrap gap-2">
            <label class="sr-only" for="add-member">Someone to add</label>
            <select id="add-member" class="input flex-[1_1_260px]" bind:value={adding}>
              <option value="">Choose someone to add</option>
              {#each addable as u (u.id)}
                <option value={u.id}>{u.display_name} ({u.email})</option>
              {/each}
            </select>
            <button class="btn h-11" disabled={!adding} onclick={add}>Add</button>
          </div>
        {/if}
        {#if problem?.part === 'members'}<Problem text={problem.text} />{/if}
        <ul class="flex flex-col">
          {#each list ?? [] as userId (userId)}
            <li class="flex min-h-12 items-center gap-3 border-b border-hover py-1.5 last:border-0">
              <Avatar {userId} size="sm" presence />
              <span class="flex flex-1 items-center gap-2 font-semibold">
                {nameOf(userId)}
                {#if userId === app.me?.id}<span class="chip bg-hover text-ink-2">You</span>{/if}
              </span>
              {#if ch.kind !== 'dm' && userId !== app.me?.id && (app.me?.role === 'admin' || ch.created_by === app.me?.id)}
                <button class="btn btn-danger" onclick={() => remove(userId)}>Remove</button>
              {/if}
            </li>
          {/each}
        </ul>
      </section>

      {#if coded.length}
        <section class="flex flex-col gap-4 border-b border-line py-6">
          <div class="flex flex-col gap-1">
            <h2 class="text-lg font-bold">Security codes</h2>
            <p class="text-sm text-ink-2">
              Messages here are encrypted. Compare the code with the other person, side by side or
              on a call: when it is the same on both screens, nobody in between can read along. A
              new password keeps it; it changes when someone resets without their recovery code.
            </p>
          </div>
          {#each coded as uid (uid)}
            <div class="flex flex-col gap-2">
              <span class="flex items-center gap-2 font-semibold">
                {nameOf(uid)}
                {#if isVerified(uid) && !s().e2e.pending[uid]}<span
                    class="chip bg-new-bg text-new-ink">Verified</span
                  >{/if}
              </span>
              {#await codeOf(uid) then shown}
                <!-- with a key to approve, the pinned code is the old key's -->
                {#if s().e2e.pending[uid]}
                  <p class="text-sm text-ink-2">
                    Their security code changed. Approve it in the conversation to see the new code,
                    then compare it before you write.
                  </p>
                {:else if shown}
                  <code class="grid w-fit grid-cols-4 gap-x-4 gap-y-1 font-mono text-[15px]">
                    {#each shown.code as group, i (i)}<span>{group}</span>{/each}
                  </code>
                  {#if !isVerified(uid)}
                    <!-- the keys of the code on screen: if either changed since, it says so -->
                    <button
                      class="btn self-start"
                      onclick={() => run('codes', async () => verifyCode(uid, shown))}
                    >
                      It is the same: mark as verified
                    </button>
                  {/if}
                {/if}
              {/await}
            </div>
          {/each}
          {#if problem?.part === 'codes'}<Problem text={problem.text} />{/if}
        </section>
      {/if}

      {#if ch.kind !== 'dm'}
        <section class="flex flex-col items-start gap-2 pt-6">
          <button class="btn btn-danger" onclick={leave}>Leave the channel</button>
          {#if problem?.part === 'leave'}<Problem text={problem.text} />{/if}
        </section>
      {/if}
    </div>
  {/if}
</div>
