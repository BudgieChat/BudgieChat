<script lang="ts">
  import { ask } from '../lib/confirm.svelte'
  import Avatar from '../components/Avatar.svelte'
  import DeleteAccount from '../components/DeleteAccount.svelte'
  import Icon from '../components/Icon.svelte'
  import Problem from '../components/Problem.svelte'
  import SaveButton from '../components/SaveButton.svelte'
  import SettingsHeader from '../components/SettingsHeader.svelte'
  import { api, errorText, type Erasure, type Report, type Role, type Setting } from '../lib/api'
  import { client } from '../lib/client.svelte'
  import { flash } from '../lib/flash.svelte'
  import { REASONS } from '../lib/report.svelte'
  import { formatTime } from '@budgiechat/core'
  import { app, channelTitle, loadMe, nameOf } from '../lib/state.svelte'

  // what failed shows in the section it belongs to
  const errors = $state({
    invite: '',
    people: '',
    reports: '',
    pro: '',
    webhooks: '',
    settings: '',
  })
  const settingsSaved = flash()
  const mailSaved = flash()
  const storeSaved = flash()
  const pushSaved = flash()

  // --- the row of sections: it stays on top and jumps ---
  const PARTS = [
    { id: 'people', label: 'People' },
    { id: 'reports', label: 'Reports' },
    { id: 'pro', label: 'Budgie Pro' },
    { id: 'email', label: 'Email' },
    { id: 'push', label: 'Push' },
    { id: 'storage', label: 'File storage' },
    { id: 'webhooks', label: 'Webhooks' },
    { id: 'settings', label: 'Settings' },
  ]
  const partId = (id: string) => 'admin-' + id
  let part = $state(PARTS[0].id)
  let scroller = $state<HTMLElement>()
  let row = $state<HTMLElement>()
  let partsNav = $state<HTMLElement>()

  function jump(id: string) {
    document.getElementById(partId(id))?.scrollIntoView()
    part = id
  }

  // the last section whose top has reached the row; the end of the page is the last one
  function onScroll() {
    const box = scroller!
    if (box.scrollTop + box.clientHeight >= box.scrollHeight - 2) {
      part = PARTS.at(-1)!.id
      return
    }
    const line = row!.getBoundingClientRect().bottom + 8
    part =
      PARTS.findLast((p) => {
        const top = document.getElementById(partId(p.id))?.getBoundingClientRect().top
        return top !== undefined && top <= line
      })?.id ?? PARTS[0].id
  }

  // on a phone the row scrolls sideways: the current one stays in sight
  $effect(() => {
    void part
    const on = partsNav?.querySelector<HTMLElement>('[aria-current]')
    if (partsNav && on) partsNav.scrollLeft = on.offsetLeft - 16
  })

  // --- invites ---
  let inviteRole = $state<Role>('member')
  let inviteEmail = $state('')
  // mail: what the server said about mailing the link; null without smtp
  type LinkMail = { mailed?: boolean; mail_error?: string }
  let invite = $state<{ link: string; expires: string; to?: string } & LinkMail>()
  let linkInput: HTMLInputElement | undefined = $state()

  async function createInvite(e: SubmitEvent) {
    e.preventDefault()
    errors.invite = ''
    try {
      const to = inviteEmail.trim() || undefined
      const res = await api<{ token: string; expires_at: string } & LinkMail>('POST', '/invites', {
        role: inviteRole,
        email: to,
      })
      invite = {
        link: `${location.origin}/invite/${res.token}`,
        expires: res.expires_at,
        to,
        mailed: res.mailed,
        mail_error: res.mail_error,
      }
    } catch (err) {
      errors.invite = errorText(err)
    }
  }

  let copied = $state('') // the link copied last, for a moment

  async function copyLink(link: string, input: HTMLInputElement | undefined) {
    // the clipboard needs https; without it the link is selected to copy by hand
    try {
      await navigator.clipboard.writeText(link)
      copied = link
      setTimeout(() => copied === link && (copied = ''), 2000)
    } catch {
      input?.select()
    }
  }

  // --- pro ---
  const lic = $derived(app.me?.license)
  const ended = $derived(!!lic && new Date(lic.expires_at) < new Date())

  async function putLicense(text: string) {
    errors.pro = ''
    try {
      await api('PUT', '/admin/license', { license: text })
      await loadMe()
    } catch (err) {
      errors.pro = errorText(err)
    }
  }

  async function uploadLicense(e: Event) {
    const input = e.currentTarget as HTMLInputElement
    const file = input.files?.[0]
    input.value = ''
    if (file) await putLicense(await file.text())
  }

  async function removeLicense() {
    if (await ask('Remove the license?', 'Pro features stop for everyone.', 'Remove'))
      await putLicense('')
  }

  // --- people ---
  const people = $derived(
    Object.values(app.users)
      .filter((u) => !u.bot && !u.deleted)
      .sort((a, b) => a.display_name.localeCompare(b.display_name)),
  )
  // the person sets the new password with the link; nobody else ever knows it
  let reset = $state<{ id: string; link: string; expires: string } & LinkMail>()
  let resetInput: HTMLInputElement | undefined = $state()

  async function resetLink(id: string) {
    errors.people = ''
    try {
      const res = await api<{ token: string; expires_at: string } & LinkMail>(
        'POST',
        `/users/${id}/reset-link`,
      )
      reset = {
        id,
        link: `${location.origin}/reset/${res.token}`,
        expires: res.expires_at,
        mailed: res.mailed,
        mail_error: res.mail_error,
      }
    } catch (err) {
      errors.people = errorText(err)
    }
  }

  async function deactivate(id: string, name: string) {
    if (
      !(await ask(
        `Deactivate ${name}?`,
        'They are logged out and cannot log in again.',
        'Deactivate',
      ))
    )
      return
    errors.people = ''
    try {
      await api('POST', `/users/${id}/deactivate`) // user.updated changes the list
    } catch (err) {
      errors.people = errorText(err)
    }
  }

  // --- deleted accounts: their messages and files go in the background ---
  let deleting = $state('') // the person whose form is open
  let erasures = $state<Erasure[]>([])
  const loadErasures = () =>
    client.api
      .erasures()
      .then((res) => (erasures = res.erasures))
      .catch((err) => (errors.people = errorText(err)))
  loadErasures()

  // the numbers move only while one runs
  $effect(() => {
    if (erasures.every((e) => e.finished_at)) return
    const t = setInterval(loadErasures, 3000)
    return () => clearInterval(t)
  })

  async function retryErasure(id: string) {
    errors.people = ''
    try {
      await client.api.retryErasure(id)
    } catch (err) {
      errors.people = errorText(err)
    }
    await loadErasures()
  }

  // --- reports ---
  let reportState = $state<'open' | 'closed'>('open')
  let reports = $state<Report[]>([])
  const reasonText = Object.fromEntries(REASONS)

  async function loadReports(state: 'open' | 'closed') {
    reportState = state
    errors.reports = ''
    try {
      const res = await client.api.reports(state)
      if (reportState === state) reports = res.reports
    } catch (err) {
      errors.reports = errorText(err)
    }
  }
  loadReports('open')

  async function onReport(action: () => Promise<void>) {
    errors.reports = ''
    try {
      await action()
      await loadReports(reportState)
    } catch (err) {
      errors.reports = errorText(err)
    }
  }

  async function deleteReported(r: Report) {
    if (
      await ask(
        'Delete this message?',
        'Everyone sees “This message was deleted.” in its place. You cannot undo this.',
        'Delete',
      )
    )
      await onReport(() => client.api.deleteReported(r.id))
  }

  function where(r: Report) {
    if (!r.message_id) return 'About the person'
    if (r.channel_kind === 'dm') return 'In a direct message'
    return r.channel_name ? `In #${r.channel_name}` : 'In a channel'
  }

  // --- webhooks ---
  type Webhook = {
    id: string
    channel_id: string
    name: string
    has_secret: boolean
    paused: boolean
  }
  let hooks = $state<Webhook[]>([])
  let hookChannel = $state('')
  let hookName = $state('')
  let hookSecret = $state('')
  let hookBusy = $state(false)
  // the token comes only on create and regenerate; it lives here until reload
  let hookUrl = $state<{ id: string; name: string; link: string }>()
  let hookInput: HTMLInputElement | undefined = $state()

  const hookChannels = $derived(
    Object.values(app.channels)
      .filter((ch) => ch.kind !== 'dm' && !ch.archived && !ch.encrypted)
      .map((ch) => ({ id: ch.id, title: channelTitle(ch) }))
      .sort((a, b) => a.title.localeCompare(b.title)),
  )
  const hookWhere = (id: string) => {
    const ch = app.channels[id]
    return ch ? channelTitle(ch) : `channel ${id}`
  }
  const hookLink = (token: string) => `${location.origin}/hooks/${token}`

  $effect(() => {
    api<{ webhooks: Webhook[] }>('GET', '/admin/webhooks')
      .then((res) => (hooks = res.webhooks))
      .catch((err) => (errors.webhooks = errorText(err)))
  })

  async function createHook(e: SubmitEvent) {
    e.preventDefault()
    errors.webhooks = ''
    hookBusy = true
    try {
      const { token, ...hook } = await api<Webhook & { token: string }>('POST', '/admin/webhooks', {
        channel_id: hookChannel,
        name: hookName.trim(),
        secret: hookSecret || undefined,
      })
      hooks = [...hooks, hook]
      hookUrl = { id: hook.id, name: hook.name, link: hookLink(token) }
      hookName = ''
      hookSecret = ''
    } catch (err) {
      errors.webhooks = errorText(err)
    } finally {
      hookBusy = false
    }
  }

  async function newHookUrl(h: Webhook) {
    if (!(await ask('New URL?', 'The old URL stops working.', 'Regenerate'))) return
    errors.webhooks = ''
    try {
      const res = await api<{ token: string }>('POST', `/admin/webhooks/${h.id}/token`)
      hookUrl = { id: h.id, name: h.name, link: hookLink(res.token) }
    } catch (err) {
      errors.webhooks = errorText(err)
    }
  }

  // one webhook is edited at a time; an empty secret box keeps the secret
  let hookEdit = $state<{
    id: string
    name: string
    channel: string
    secret: string
    unsign: boolean
  }>()

  function editHook(h: Webhook) {
    errors.webhooks = ''
    hookEdit = { id: h.id, name: h.name, channel: h.channel_id, secret: '', unsign: false }
  }

  async function saveHook(e: SubmitEvent) {
    e.preventDefault()
    if (!hookEdit) return
    const { id, name, channel, secret, unsign } = hookEdit
    errors.webhooks = ''
    hookBusy = true
    try {
      const hook = await api<Webhook>('PATCH', `/admin/webhooks/${id}`, {
        name: name.trim(),
        channel_id: channel,
        secret: unsign ? '' : secret || undefined,
      })
      hooks = hooks.map((x) => (x.id === id ? hook : x))
      hookEdit = undefined
    } catch (err) {
      errors.webhooks = errorText(err)
    } finally {
      hookBusy = false
    }
  }

  async function deleteHook(h: Webhook) {
    if (!(await ask('Delete webhook?', 'Its old messages stay.', 'Delete'))) return
    errors.webhooks = ''
    try {
      await api('DELETE', `/admin/webhooks/${h.id}`)
      hooks = hooks.filter((x) => x.id !== h.id)
      if (hookUrl?.id === h.id) hookUrl = undefined
    } catch (err) {
      errors.webhooks = errorText(err)
    }
  }

  // --- settings ---
  let settings = $state<Setting[]>([])
  let edits = $state<Record<string, string>>({}) // key -> value typed in

  $effect(() => {
    api<{ settings: Setting[] }>('GET', '/admin/settings')
      .then((res) => (settings = res.settings))
      .catch((err) => (errors.settings = errorText(err)))
  })

  async function saveSettings(e: SubmitEvent) {
    e.preventDefault()
    errors.settings = ''
    const changes: Record<string, number | string> = {}
    for (const s of settings) {
      const v = edits[s.key]
      if (v === undefined || v === String(s.value)) continue
      changes[s.key] = typeof s.default === 'number' ? Number(v) : v
    }
    try {
      const res = await api<{ settings: Setting[] }>('PATCH', '/admin/settings', changes)
      settings = res.settings
      edits = {}
      settingsSaved.fire()
      await loadMe() // the limits may have changed
    } catch (err) {
      errors.settings = errorText(err)
    }
  }

  // settings grouped by the first part of the key; what is left goes under Server
  const GROUPS: [string, string[]][] = [
    ['Uploads and storage', ['upload', 'storage']],
    ['Avatars', ['avatar']],
    ['Messages', ['message', 'dm', 'webhook']],
    ['Sign-in', ['auth']],
    ['Notifications', ['notify']],
  ]
  const groups = $derived.by(() => {
    const prefix = (s: Setting) => s.key.split('.')[0]
    const known = GROUPS.flatMap(([, p]) => p)
    return [
      ...GROUPS.map(([title, p]) => ({
        title,
        list: settings.filter((s) => p.includes(prefix(s))),
      })),
      // these have their own forms below
      {
        title: 'Server',
        list: settings.filter(
          (s) => !known.includes(prefix(s)) && !['smtp', 's3', 'files', 'push'].includes(prefix(s)),
        ),
      },
    ].filter((g) => g.list.length)
  })
  const UNITS: Record<string, string> = {
    mb: 'MB',
    kb: 'KB',
    gb: 'GB',
    px: 'px',
    s: 's',
    h: 'h',
    days: 'days',
  }
  const unit = (key: string) => UNITS[key.split('_').at(-1)!] ?? ''
  const inputId = (key: string) => 's-' + key.replace(/[._]/g, '-')

  // --- email and file storage: their own forms over the same settings ---
  let typed = $state<Record<string, string>>({}) // key -> value typed in
  const setting = (key: string) => settings.find((s) => s.key === key)
  const shown = (key: string) => typed[key] ?? String(setting(key)?.value ?? '')

  // saves what was typed in these keys; an empty secret box keeps the saved secret
  async function saveKeys(keys: string[], extra: Record<string, string> = {}) {
    const changes: Record<string, number | string> = { ...extra }
    for (const key of keys) {
      const v = typed[key]
      const s = setting(key)
      if (v === undefined || !s || (s.secret ? v === '' : v === String(s.value))) continue
      changes[key] = typeof s.default === 'number' ? Number(v) : v.trim()
    }
    if (!Object.keys(changes).length) return
    const res = await api<{ settings: Setting[] }>('PATCH', '/admin/settings', changes)
    settings = res.settings
    for (const key of keys) delete typed[key]
  }

  // runs an action of a form and shows how it went in that form
  function act(msg: { error: string; notice: string }, run: () => Promise<string>) {
    msg.error = ''
    msg.notice = ''
    return run()
      .then((text) => (msg.notice = text))
      .catch((err) => (msg.error = errorText(err)))
  }

  const SMTP = ['smtp.host', 'smtp.port', 'smtp.username', 'smtp.password', 'smtp.from']
  const mailMsg = $state({ error: '', notice: '' })
  let testing = $state(false)
  let pwCleared = $state(false)

  // the server drops the saved password when the host changes
  async function saveMail() {
    const had = setting('smtp.password')?.set
    await saveKeys(SMTP)
    pwCleared = !!had && !setting('smtp.password')?.set
  }

  function onSaveMail(e: SubmitEvent) {
    e.preventDefault()
    act(mailMsg, async () => {
      await saveMail()
      mailSaved.fire()
      return ''
    })
  }

  function sendTest() {
    testing = true
    act(mailMsg, async () => {
      await saveMail()
      const res = await api<{ to: string }>('POST', '/admin/mail/test')
      return `Test mail sent to ${res.to}. Look in the inbox, and in spam.`
    }).finally(() => (testing = false))
  }

  const S3 = ['s3.endpoint', 's3.region', 's3.bucket', 's3.access_key', 's3.secret_key']
  const storeMsg = $state({ error: '', notice: '' })
  let checking = $state(false)
  let use = $state<{ storage: string; files: number; bytes: number }[]>([])
  const loadUse = () =>
    api<{ use: typeof use }>('GET', '/admin/storage').then((res) => (use = res.use))

  $effect(() => {
    loadUse().catch((err) => (storeMsg.error = errorText(err)))
  })

  function onSaveStorage(e: SubmitEvent) {
    e.preventDefault()
    act(storeMsg, async () => {
      await saveKeys(['files.storage', ...S3])
      storeSaved.fire()
      return ''
    })
  }

  function checkS3() {
    checking = true
    act(storeMsg, async () => {
      await saveKeys(S3)
      await api('POST', '/admin/storage/test')
      return 'S3 works: a test file was written, read back and deleted.'
    }).finally(() => (checking = false))
  }

  // --- push: the key from Budgie Cloud and how far the month is ---
  const pushMsg = $state({ error: '', notice: '' })
  let push = $state<{
    relay: boolean
    key_set?: boolean
    usage?: { plan: string; month: string; used: number; limit: number }
  }>()
  const loadPush = () =>
    api<NonNullable<typeof push>>('GET', '/admin/push').then((res) => (push = res))

  $effect(() => {
    loadPush().catch((err) => (pushMsg.error = errorText(err)))
  })

  function savePush(extra: Record<string, string> = {}) {
    return act(pushMsg, async () => {
      await saveKeys(['push.relay_key'], extra)
      pushSaved.fire()
      push = undefined
      await loadPush()
      return ''
    })
  }

  function onSavePush(e: SubmitEvent) {
    e.preventDefault()
    savePush()
  }

  const size = (n: number) =>
    n < 1 << 20
      ? `${Math.ceil(n / 1024)} KB`
      : n < 1 << 30
        ? `${(n / (1 << 20)).toFixed(1)} MB`
        : `${(n / (1 << 30)).toFixed(1)} GB`
</script>

<div bind:this={scroller} class="flex-1 overflow-y-auto bg-panel" onscroll={onScroll}>
  <SettingsHeader tab="admin" />
  {#if app.me?.role !== 'admin'}
    <p class="p-6">Only admins can see this page.</p>
  {:else}
    <div
      bind:this={row}
      class="sticky top-0 z-10 border-b border-line bg-panel px-6 py-3 max-md:px-4"
    >
      <nav
        bind:this={partsNav}
        aria-label="Admin sections"
        class="inline-flex max-w-full flex-wrap gap-1 rounded-[14px] bg-hover p-1 [scrollbar-width:none] max-md:flex-nowrap max-md:overflow-x-auto"
      >
        {#each PARTS as p (p.id)}
          <button
            aria-current={part === p.id ? 'true' : undefined}
            class={[
              'h-8 shrink-0 cursor-pointer rounded-full px-3 text-[13px] font-semibold whitespace-nowrap max-md:h-10',
              part === p.id
                ? 'bg-white text-ink shadow-[0_1px_3px_rgba(24,32,27,0.12)]'
                : 'text-ink-2 hover:bg-white/60',
            ]}
            onclick={() => jump(p.id)}>{p.label}</button
          >
        {/each}
      </nav>
    </div>
    <div class="flex max-w-[960px] flex-col px-6 pb-8 max-md:px-4">
      <section
        id={partId('people')}
        class="flex scroll-mt-16 max-md:scroll-mt-[72px] flex-col gap-3.5 border-b border-line py-6"
      >
        <div class="flex flex-col gap-1">
          <h2 class="text-lg font-bold">Invite someone</h2>
          <p class="text-sm text-ink-2">One person can use a link once, within 7 days.</p>
        </div>
        <form class="flex flex-wrap items-end gap-3" onsubmit={createInvite}>
          <div class="flex flex-col gap-1.5">
            <label for="invite-role" class="text-[13px] font-semibold">Role</label>
            <select id="invite-role" class="input w-40" bind:value={inviteRole}>
              <option value="member">Member</option>
              <option value="admin">Admin</option>
            </select>
          </div>
          <div class="flex min-w-64 flex-[1_1_280px] flex-col gap-1.5">
            <label for="invite-email" class="text-[13px] font-semibold">
              Email <span class="font-normal text-ink-2"
                >(optional, only this email can use the link)</span
              >
            </label>
            <input
              id="invite-email"
              class="input"
              type="email"
              placeholder="name@example.com"
              bind:value={inviteEmail}
            />
          </div>
          <button class="btn btn-primary h-11 px-5">Make a link</button>
        </form>
        {#if invite}
          <div class="flex flex-col gap-1.5 rounded-[14px] bg-stage p-3.5">
            <div class="flex flex-wrap gap-2">
              <label class="sr-only" for="invite-link">Invite link</label>
              <input
                id="invite-link"
                class="input min-h-10 flex-[1_1_280px] font-mono text-[13px]"
                readonly
                value={invite.link}
                bind:this={linkInput}
              />
              <button class="btn" onclick={() => copyLink(invite!.link, linkInput)}
                ><Icon name="copy" size={18} />{copied === invite.link ? 'Copied' : 'Copy'}</button
              >
            </div>
            <p class="text-xs text-meta">
              {#if invite.mailed}Sent to {invite.to}.
              {/if}Works until {formatTime(invite.expires)}.
            </p>
            {#if invite.mail_error}<Problem
                text={`The mail didn't go out: ${invite.mail_error}. Send the link yourself.`}
              />{/if}
          </div>
        {/if}
        {#if errors.invite}<Problem text={errors.invite} />{/if}
      </section>

      <section class="flex flex-col gap-2 border-b border-line py-6">
        <h2 class="mb-1.5 text-lg font-bold">People</h2>
        {#if errors.people}<Problem text={errors.people} />{/if}
        <ul class="flex flex-col">
          {#each people as u (u.id)}
            <li class="flex flex-col gap-2.5 border-b border-hover py-2.5 last:border-0">
              <div class="flex flex-wrap items-center gap-3">
                <Avatar userId={u.id} />
                <div class="flex min-w-0 flex-[1_1_220px] flex-col">
                  <span class="flex items-center gap-2 font-bold">
                    {u.display_name}
                    {#if u.id === app.me?.id}<span class="chip bg-hover text-ink-2">You</span>{/if}
                  </span>
                  <span class="truncate text-[13px] text-ink-2">{u.email} · {u.role}</span>
                </div>
                {#if u.deactivated}
                  <span class="chip bg-error-bg text-error-text">Deactivated</span>
                {/if}
                <div class="flex flex-wrap gap-2">
                  {#if !u.deactivated}
                    <button class="btn" onclick={() => resetLink(u.id)}>Reset link</button>
                    {#if u.id !== app.me?.id}
                      <button
                        class="btn btn-danger"
                        onclick={() => deactivate(u.id, u.display_name)}
                      >
                        Deactivate
                      </button>
                    {/if}
                  {/if}
                  {#if u.id !== app.me?.id}
                    <button
                      class="btn btn-danger"
                      aria-expanded={deleting === u.id}
                      onclick={() => (deleting = deleting === u.id ? '' : u.id)}
                    >
                      Delete
                    </button>
                  {/if}
                </div>
              </div>
              {#if deleting === u.id}
                <div class="ml-12 rounded-[14px] bg-stage p-3.5 max-md:ml-0">
                  <DeleteAccount
                    user={u}
                    oncancel={() => (deleting = '')}
                    ondone={() => {
                      deleting = ''
                      loadErasures()
                      loadReports(reportState) // the ones about them went too
                    }}
                  />
                </div>
              {/if}
              {#if reset?.id === u.id}
                <div class="ml-12 flex flex-col gap-1.5 rounded-[14px] bg-stage p-3.5 max-md:ml-0">
                  <div class="flex flex-wrap gap-2">
                    <label class="sr-only" for="reset-link">Reset link for {u.display_name}</label>
                    <input
                      id="reset-link"
                      class="input min-h-10 flex-[1_1_280px] font-mono text-[13px]"
                      readonly
                      value={reset.link}
                      bind:this={resetInput}
                    />
                    <button class="btn" onclick={() => copyLink(reset!.link, resetInput)}
                      ><Icon name="copy" size={18} />{copied === reset.link
                        ? 'Copied'
                        : 'Copy'}</button
                    >
                  </div>
                  {#if reset.mail_error}<Problem
                      text={`The mail didn't go out: ${reset.mail_error}. Send the link yourself.`}
                    />{/if}
                  <p class="text-xs text-meta">
                    {reset.mailed ? `Sent to ${u.email}.` : `Send it to ${u.display_name}.`} They pick
                    a new password with it and are logged out everywhere else. Works once, until {formatTime(
                      reset.expires,
                    )}. Their older encrypted messages stay locked until someone in each
                    conversation gives them back.
                  </p>
                </div>
              {/if}
            </li>
          {/each}
        </ul>
        {#if erasures.length}
          <h3 class="label pt-3.5">Deleted accounts</h3>
          <ul class="flex flex-col">
            {#each erasures as e (e.id)}
              <li
                class="flex flex-wrap items-center gap-3 border-b border-hover py-2.5 text-sm last:border-0"
              >
                <span class="min-w-0 flex-[1_1_220px]">
                  No. {e.user_id}
                  <span class="text-ink-2"
                    >· {formatTime(e.created_at)}, by {e.by_self ? 'the person' : 'an admin'}</span
                  >
                </span>
                {#if e.finished_at}
                  <span class="chip bg-ok-bg text-ok-text">Deleted</span>
                {:else if e.error}
                  <span class="text-error-text"
                    >{e.error === 'storage'
                      ? 'The file storage does not answer.'
                      : 'Something went wrong.'} Tries again by itself.</span
                  >
                  <button class="btn" onclick={() => retryErasure(e.id)}>Try now</button>
                {:else}
                  <span class="text-ink-2"
                    >Deleting, {e.done.toLocaleString('en')} of {e.total.toLocaleString('en')} messages</span
                  >
                {/if}
              </li>
            {/each}
          </ul>
        {/if}
      </section>

      <section
        id={partId('reports')}
        class="flex scroll-mt-16 max-md:scroll-mt-[72px] flex-col gap-3.5 border-b border-line py-6"
      >
        <div class="flex flex-wrap items-center gap-3">
          <h2 class="flex-1 text-lg font-bold">Reports</h2>
          <button
            class="btn"
            onclick={() => loadReports(reportState === 'open' ? 'closed' : 'open')}
            >{reportState === 'open' ? 'Show closed' : 'Show open'}</button
          >
        </div>
        <ul class="flex flex-col">
          {#each reports as r (r.id)}
            {@const person = app.users[r.user_id]}
            <li class="flex flex-col gap-2.5 border-b border-hover py-3.5 last:border-0">
              <div class="flex flex-wrap items-center gap-3">
                <Avatar userId={r.user_id} />
                <div class="flex min-w-0 flex-[1_1_220px] flex-col">
                  <span class="flex flex-wrap items-center gap-2 font-bold"
                    >{nameOf(r.user_id)}
                    <span class="chip bg-error-bg text-error-text">{reasonText[r.reason]}</span>
                    {#if person?.deactivated}<span class="chip bg-hover text-ink-2"
                        >Deactivated</span
                      >{/if}</span
                  >
                  <span class="text-[13px] text-ink-2"
                    >{where(r)} · {formatTime(r.created_at)}, reported by {r.reporter_id
                      ? nameOf(r.reporter_id)
                      : 'a deleted account'}{r.closed_by
                      ? `, closed by ${nameOf(r.closed_by)}`
                      : ''}</span
                  >
                </div>
              </div>
              {#if r.text || r.files}
                <blockquote
                  class="max-h-60 overflow-y-auto rounded-[14px] bg-stage p-3.5 text-sm [overflow-wrap:anywhere] whitespace-pre-wrap"
                >
                  {r.text}{#if r.files}<span class="block text-ink-2"
                      >{r.files === 1 ? '1 file' : `${r.files} files`}</span
                    >{/if}
                </blockquote>
              {/if}
              {#if r.sealed}
                <p class="text-xs text-meta">
                  An encrypted message. This text came from the reporter's app; the server could not
                  check it.
                </p>
              {/if}
              {#if r.note}
                <p class="text-sm [overflow-wrap:anywhere] whitespace-pre-wrap">Note: {r.note}</p>
              {/if}
              <div class="flex flex-wrap gap-2">
                {#if r.message_deleted}
                  <span class="chip bg-hover text-ink-2">Message deleted</span>
                {:else if r.message_id}
                  <button class="btn btn-danger" onclick={() => deleteReported(r)}
                    >Delete message</button
                  >
                {/if}
                {#if person && !person.deactivated}
                  <button
                    class="btn btn-danger"
                    onclick={() => deactivate(person.id, person.display_name)}>Deactivate</button
                  >
                {/if}
                {#if !r.closed_at}
                  <button class="btn" onclick={() => onReport(() => client.api.closeReport(r.id))}
                    >Close report</button
                  >
                {/if}
              </div>
            </li>
          {:else}
            <li class="text-sm text-ink-2">
              {reportState === 'open'
                ? 'No open reports.'
                : 'No closed reports. They are deleted after 30 days.'}
            </li>
          {/each}
        </ul>
        {#if errors.reports}<Problem text={errors.reports} />{/if}
      </section>

      <section
        id={partId('pro')}
        class="flex scroll-mt-16 max-md:scroll-mt-[72px] flex-col gap-3 border-b border-line py-6"
      >
        <div class="flex flex-col gap-1">
          <h2 class="text-lg font-bold">Budgie Pro</h2>
          <p class="text-sm text-ink-2">
            Pro adds Focus to Do not disturb. A license is made for this workspace's id:
            <code class="font-mono text-[13px]">{app.me?.workspace.uid}</code>
          </p>
        </div>
        {#if !app.me?.pro_build}
          <p class="text-sm">
            This server is built from the open source code, without Pro. Install the official Budgie
            binary to use a license; the data stays as it is.
          </p>
        {:else}
          {#if !lic}
            <p class="text-sm">No license.</p>
          {:else if !lic.on}
            <p class="text-sm text-error-text">
              The {lic.plan} license for {lic.customer} ended. Pro features are off.
            </p>
          {:else if ended}
            <p class="text-sm text-error-text">
              The {lic.plan} license for {lic.customer} ended on {formatTime(lic.expires_at)}. Pro
              keeps working until {formatTime(lic.grace_until)}.
            </p>
          {:else}
            <p class="text-sm">
              {lic.plan} for {lic.customer}, until {formatTime(lic.expires_at)}.
            </p>
          {/if}
          <div class="flex flex-wrap gap-2">
            <label class="btn">
              Upload a license file
              <input
                class="sr-only"
                type="file"
                accept=".txt,.license,text/plain"
                onchange={uploadLicense}
              />
            </label>
            {#if lic}<button class="btn btn-danger" onclick={removeLicense}>Remove</button>{/if}
          </div>
          {#if errors.pro}<Problem text={errors.pro} />{/if}
        {/if}
      </section>

      <section
        id={partId('email')}
        class="flex scroll-mt-16 max-md:scroll-mt-[72px] flex-col gap-3.5 border-b border-line py-6"
      >
        <div class="flex flex-col gap-1">
          <h2 class="text-lg font-bold">Email</h2>
          <p class="text-sm text-ink-2">
            Budgie sends mail through your SMTP server. For Gmail: host smtp.gmail.com, port 587,
            your address as username and an app password.
          </p>
        </div>
        <form class="grid grid-cols-2 gap-3 max-md:grid-cols-1" onsubmit={onSaveMail}>
          {#each [['smtp.host', 'Host', 'text', 'smtp.gmail.com'], ['smtp.port', 'Port', 'number', '587'], ['smtp.username', 'Username', 'text', 'you@gmail.com'], ['smtp.from', 'From address', 'email', 'budgie@example.com']] as [key, label, type, placeholder] (key)}
            <div class="flex flex-col gap-1.5">
              <label for={inputId(key)} class="text-[13px] font-semibold">{label}</label>
              <input
                id={inputId(key)}
                class="input"
                {type}
                {placeholder}
                min={type === 'number' ? 1 : undefined}
                max={type === 'number' ? 65535 : undefined}
                value={shown(key)}
                oninput={(e) => (typed[key] = e.currentTarget.value)}
              />
            </div>
          {/each}
          <div class="flex flex-col gap-1.5">
            <label for={inputId('smtp.password')} class="text-[13px] font-semibold">Password</label>
            <input
              id={inputId('smtp.password')}
              class="input"
              type="password"
              autocomplete="new-password"
              placeholder={setting('smtp.password')?.set ? 'Saved, type to change' : ''}
              value={typed['smtp.password'] ?? ''}
              oninput={(e) => (typed['smtp.password'] = e.currentTarget.value)}
            />
            {#if pwCleared}
              <p class="text-xs text-meta">Changing the host clears the saved password.</p>
            {/if}
          </div>
          <div class="flex items-end gap-2">
            {#if setting('smtp.password')?.set}
              <button
                type="button"
                class="btn btn-danger h-11"
                onclick={() =>
                  act(mailMsg, async () => (await saveKeys([], { 'smtp.password': '' }), ''))}
                >Remove password</button
              >
            {/if}
          </div>
          <div class="col-span-full flex flex-wrap justify-end gap-2 pt-1">
            <button type="button" class="btn h-11 px-5" disabled={testing} onclick={sendTest}
              >{testing ? 'Sending…' : 'Send a test mail to me'}</button
            >
            <SaveButton class="h-11 px-6" label="Save email settings" saved={mailSaved.on} />
          </div>
        </form>
        {#if mailMsg.error}<Problem text={mailMsg.error} />{/if}
        {#if mailMsg.notice}<Problem text={mailMsg.notice} done />{/if}
      </section>

      <section
        id={partId('push')}
        class="flex scroll-mt-16 max-md:scroll-mt-[72px] flex-col gap-3.5 border-b border-line py-6"
      >
        <div class="flex flex-col gap-1">
          <h2 class="text-lg font-bold">Push</h2>
          {#if push?.relay === false}
            <p class="text-sm text-ink-2">
              This server does not push through Budgie Cloud. Set PUSH_MODE=relay to use the store
              apps.
            </p>
          {:else}
            <p class="text-sm text-ink-2">
              The store apps get their notifications through Budgie Cloud. Add a workspace there and
              paste its key here. Pushes carry only ids, no message text.
            </p>
          {/if}
        </div>
        {#if push?.relay !== false}
          <form class="flex flex-col gap-3" onsubmit={onSavePush}>
            <div class="flex flex-col gap-1.5">
              <label for={inputId('push.relay_key')} class="text-[13px] font-semibold"
                >Relay key</label
              >
              <input
                id={inputId('push.relay_key')}
                class="input"
                type="password"
                autocomplete="off"
                placeholder={setting('push.relay_key')?.set
                  ? `Saved, ends in ${setting('push.relay_key')?.last4}. Type to change`
                  : 'bdg_...'}
                value={typed['push.relay_key'] ?? ''}
                oninput={(e) => (typed['push.relay_key'] = e.currentTarget.value)}
              />
            </div>
            {#if push?.usage}
              <span class="text-sm text-ink-2"
                >{push.usage.used.toLocaleString()} of {push.usage.limit.toLocaleString()} pushes in
                {push.usage.month}, {push.usage.plan} plan</span
              >
            {:else if push?.key_set === false}
              <span class="text-sm text-ink-2">No key yet, so phones get no pushes.</span>
            {/if}
            <div class="flex flex-wrap justify-end gap-2 pt-1">
              {#if setting('push.relay_key')?.set}
                <button
                  type="button"
                  class="btn btn-danger h-11"
                  onclick={() => savePush({ 'push.relay_key': '' })}>Remove key</button
                >
              {/if}
              <SaveButton class="h-11 px-6" label="Save key" saved={pushSaved.on} />
            </div>
          </form>
        {/if}
        {#if pushMsg.error}<Problem text={pushMsg.error} />{/if}
      </section>

      <section
        id={partId('storage')}
        class="flex scroll-mt-16 max-md:scroll-mt-[72px] flex-col gap-3.5 border-b border-line py-6"
      >
        <div class="flex flex-col gap-1">
          <h2 class="text-lg font-bold">File storage</h2>
          <p class="text-sm text-ink-2">
            Where new uploads go. Files already stored stay where they are until you move them.
          </p>
        </div>
        <form class="grid grid-cols-2 gap-3 max-md:grid-cols-1" onsubmit={onSaveStorage}>
          <fieldset class="col-span-full flex flex-wrap gap-5">
            <legend class="pb-1.5 text-[13px] font-semibold">New uploads go to</legend>
            {#each [['disk', "This server's disk"], ['s3', 'An S3 bucket (AWS, Cloudflare R2, MinIO, …)']] as [value, label] (value)}
              <label class="flex items-center gap-2 text-sm">
                <input
                  type="radio"
                  name="files-storage"
                  {value}
                  checked={shown('files.storage') === value}
                  onchange={() => (typed['files.storage'] = value)}
                />
                {label}
              </label>
            {/each}
          </fieldset>
          {#each [['s3.endpoint', 'Endpoint', 'https://s3.eu-central-1.amazonaws.com'], ['s3.region', 'Region', 'eu-central-1, or auto for R2'], ['s3.bucket', 'Bucket', 'budgie-files'], ['s3.access_key', 'Access key', '']] as [key, label, placeholder] (key)}
            <div class="flex flex-col gap-1.5">
              <label for={inputId(key)} class="text-[13px] font-semibold">{label}</label>
              <input
                id={inputId(key)}
                class="input"
                {placeholder}
                value={shown(key)}
                oninput={(e) => (typed[key] = e.currentTarget.value)}
              />
            </div>
          {/each}
          <div class="flex flex-col gap-1.5">
            <label for={inputId('s3.secret_key')} class="text-[13px] font-semibold"
              >Secret key</label
            >
            <input
              id={inputId('s3.secret_key')}
              class="input"
              type="password"
              autocomplete="new-password"
              placeholder={setting('s3.secret_key')?.set ? 'Saved, type to change' : ''}
              value={typed['s3.secret_key'] ?? ''}
              oninput={(e) => (typed['s3.secret_key'] = e.currentTarget.value)}
            />
          </div>
          <div class="col-span-full flex flex-col gap-1 text-sm text-ink-2">
            {#each use as u (u.storage)}
              <span
                >{u.storage === 's3' ? 'In S3' : 'On disk'}: {u.files} files, {size(u.bytes)}</span
              >
            {:else}
              <span>No files yet.</span>
            {/each}
            <span>
              To move the files already stored, run <code class="font-mono text-[13px]"
                >budgie move-files s3</code
              >
              (or <code class="font-mono text-[13px]">disk</code>) on the server. It can stop and
              run again at any time.
            </span>
          </div>
          <div class="col-span-full flex flex-wrap justify-end gap-2 pt-1">
            <button type="button" class="btn h-11 px-5" disabled={checking} onclick={checkS3}
              >{checking ? 'Checking…' : 'Test the S3 settings'}</button
            >
            <SaveButton class="h-11 px-6" label="Save file storage" saved={storeSaved.on} />
          </div>
        </form>
        {#if storeMsg.error}<Problem text={storeMsg.error} />{/if}
        {#if storeMsg.notice}<Problem text={storeMsg.notice} done />{/if}
      </section>

      <section
        id={partId('webhooks')}
        class="flex scroll-mt-16 max-md:scroll-mt-[72px] flex-col gap-3.5 border-b border-line py-6"
      >
        <div class="flex flex-col gap-1">
          <h2 class="text-lg font-bold">Webhooks</h2>
          <p class="text-sm text-ink-2">Other services post messages to a channel with a URL.</p>
        </div>
        <ul class="flex flex-col">
          {#each hooks as h (h.id)}
            {#if hookEdit?.id === h.id}
              <li class="border-b border-hover py-2.5 last:border-0">
                <form class="flex flex-wrap items-end gap-3" onsubmit={saveHook}>
                  <div class="flex flex-col gap-1.5">
                    <label for="edit-hook-channel" class="text-[13px] font-semibold">Channel</label>
                    <select
                      id="edit-hook-channel"
                      class="input w-48"
                      required
                      bind:value={hookEdit.channel}
                    >
                      <!-- an archived channel, or one the admin left, is not in the list; keep it so the select does not move the webhook -->
                      {#if !hookChannels.some((ch) => ch.id === h.channel_id)}
                        <option value={h.channel_id}
                          >{hookWhere(h.channel_id)}{h.paused ? ' (archived)' : ''}</option
                        >
                      {/if}
                      {#each hookChannels as ch (ch.id)}
                        <option value={ch.id}>{ch.title}</option>
                      {/each}
                    </select>
                  </div>
                  <div class="flex min-w-48 flex-[1_1_200px] flex-col gap-1.5">
                    <label for="edit-hook-name" class="text-[13px] font-semibold">Name</label>
                    <input
                      id="edit-hook-name"
                      class="input"
                      maxlength="80"
                      required
                      bind:value={hookEdit.name}
                    />
                  </div>
                  <div class="flex min-w-48 flex-[1_1_200px] flex-col gap-1.5">
                    <label for="edit-hook-secret" class="text-[13px] font-semibold">Secret</label>
                    <input
                      id="edit-hook-secret"
                      class="input"
                      type="password"
                      maxlength="256"
                      autocomplete="off"
                      disabled={hookEdit.unsign}
                      placeholder={h.has_secret ? 'Saved, type to change' : 'None'}
                      bind:value={hookEdit.secret}
                    />
                    {#if h.has_secret}
                      <label class="flex items-center gap-2 text-xs text-meta">
                        <input type="checkbox" bind:checked={hookEdit.unsign} /> Remove the secret
                      </label>
                    {/if}
                  </div>
                  <div class="flex gap-2">
                    <button class="btn" type="button" onclick={() => (hookEdit = undefined)}
                      >Cancel</button
                    >
                    <button class="btn btn-primary" disabled={!hookEdit.name.trim() || hookBusy}
                      >Save</button
                    >
                  </div>
                </form>
              </li>
            {:else}
              <li
                class="flex flex-wrap items-center gap-3 border-b border-hover py-2.5 last:border-0"
              >
                <div class="flex min-w-0 flex-[1_1_220px] flex-col">
                  <span class="flex items-center gap-2 font-bold">
                    {h.name}
                    {#if h.has_secret}<span class="chip bg-hover text-ink-2">signed</span>{/if}
                    {#if h.paused}<span
                        class="chip bg-hover text-ink-2"
                        title="Its channel is archived, so posts are turned away until it is unarchived"
                        >paused</span
                      >{/if}
                  </span>
                  <span class="truncate text-[13px] text-ink-2">{hookWhere(h.channel_id)}</span>
                </div>
                <div class="flex gap-2">
                  <button class="btn" onclick={() => editHook(h)}>Edit</button>
                  <button class="btn" onclick={() => newHookUrl(h)}>New URL</button>
                  <button class="btn btn-danger" onclick={() => deleteHook(h)}>Delete</button>
                </div>
              </li>
            {/if}
          {:else}
            <li class="text-sm text-ink-2">No webhooks yet.</li>
          {/each}
        </ul>
        <form class="flex flex-wrap items-end gap-3" onsubmit={createHook}>
          <div class="flex flex-col gap-1.5">
            <label for="hook-channel" class="text-[13px] font-semibold">Channel</label>
            <select id="hook-channel" class="input w-48" required bind:value={hookChannel}>
              <option value="" disabled>Pick one</option>
              {#each hookChannels as ch (ch.id)}
                <option value={ch.id}>{ch.title}</option>
              {/each}
            </select>
          </div>
          <div class="flex min-w-48 flex-[1_1_200px] flex-col gap-1.5">
            <label for="hook-name" class="text-[13px] font-semibold">Name</label>
            <input
              id="hook-name"
              class="input"
              maxlength="80"
              required
              placeholder="GitHub"
              bind:value={hookName}
            />
          </div>
          <div class="flex min-w-48 flex-[1_1_200px] flex-col gap-1.5">
            <label for="hook-secret" class="text-[13px] font-semibold">
              Secret <span class="font-normal text-ink-2">(optional)</span>
            </label>
            <input
              id="hook-secret"
              class="input"
              type="password"
              maxlength="256"
              autocomplete="off"
              aria-describedby="hook-secret-hint"
              bind:value={hookSecret}
            />
            <p id="hook-secret-hint" class="text-xs text-meta">
              With a secret, only the /github, /gitlab, /sentry and /standard URLs work. GitLab
              takes its signing token or a secret token. For a Standard Webhooks sender with public
              keys, enter its endpoint ID, a space, then the whpk_ key. Any other secret needs 16
              characters or more.
            </p>
          </div>
          <button class="btn btn-primary h-11 px-5" disabled={!hookName.trim() || hookBusy}
            >Add webhook</button
          >
        </form>
        {#if hookUrl}
          <div class="flex flex-col gap-1.5 rounded-[14px] bg-stage p-3.5">
            <div class="flex flex-wrap gap-2">
              <label class="sr-only" for="hook-url">URL for {hookUrl.name}</label>
              <input
                id="hook-url"
                class="input min-h-10 flex-[1_1_280px] font-mono text-[13px]"
                readonly
                value={hookUrl.link}
                bind:this={hookInput}
              />
              <button class="btn" onclick={() => copyLink(hookUrl!.link, hookInput)}
                ><Icon name="copy" size={18} />{copied === hookUrl.link ? 'Copied' : 'Copy'}</button
              >
            </div>
            <p class="text-xs text-meta">
              Shown once. Add /github, /gitlab or /sentry to the URL for those services, /standard
              for one that sends Standard Webhooks.
            </p>
          </div>
        {/if}
        {#if errors.webhooks}<Problem text={errors.webhooks} />{/if}
      </section>

      <section id={partId('settings')} class="scroll-mt-16 max-md:scroll-mt-[72px] pt-6">
        <form class="flex flex-col gap-1.5" onsubmit={saveSettings}>
          <div class="flex flex-col gap-1 pb-1.5">
            <h2 class="text-lg font-bold">Workspace settings</h2>
            <p class="text-sm text-ink-2">Changes apply right away, no restart.</p>
          </div>
          {#each groups as g (g.title)}
            <div class="flex flex-col pt-3.5">
              <h3 class="label pb-1">{g.title}</h3>
              {#each g.list as s (s.key)}
                <div class="flex flex-wrap items-center gap-4 border-b border-hover py-2.5">
                  <label
                    for={inputId(s.key)}
                    class="flex min-w-0 flex-[1_1_320px] flex-col gap-0.5"
                  >
                    <span class="flex flex-wrap items-center gap-2">
                      <code class="font-mono text-[13px]">{s.key}</code>
                      {#if s.value !== s.default}
                        <span class="chip bg-new-bg py-0 text-new-ink">changed</span>
                      {/if}
                    </span>
                    <span class="text-xs text-meta">
                      default {s.default}, {s.min} to {s.max}
                    </span>
                  </label>
                  <div class="flex items-center gap-2">
                    <input
                      id={inputId(s.key)}
                      class="input min-h-10 w-[150px] py-2 text-right"
                      type="number"
                      required
                      min={s.min}
                      max={s.max}
                      value={edits[s.key] ?? s.value}
                      oninput={(e) => (edits[s.key] = e.currentTarget.value)}
                    />
                    <span class="w-10 text-xs text-meta">{unit(s.key)}</span>
                  </div>
                </div>
              {/each}
            </div>
          {/each}
          {#if errors.settings}<Problem class="pt-3" text={errors.settings} />{/if}
          <div class="flex justify-end pt-4">
            <SaveButton class="h-11 px-6" label="Save settings" saved={settingsSaved.on} />
          </div>
        </form>
      </section>
    </div>
  {/if}
</div>
