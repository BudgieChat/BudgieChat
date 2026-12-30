<script lang="ts">
  import Avatar from '../components/Avatar.svelte'
  import DeleteAccount from '../components/DeleteAccount.svelte'
  import DndSettings from '../components/DndSettings.svelte'
  import ExportData from '../components/ExportData.svelte'
  import Icon from '../components/Icon.svelte'
  import NewPassword from '../components/NewPassword.svelte'
  import Problem from '../components/Problem.svelte'
  import RecoveryCode from '../components/RecoveryCode.svelte'
  import SaveButton from '../components/SaveButton.svelte'
  import SettingsHeader from '../components/SettingsHeader.svelte'
  import { api, ApiError, errorText, type Me } from '../lib/api'
  import { client } from '../lib/client.svelte'
  import { active, e2e, myKey } from '../lib/e2e.svelte'
  import { flash } from '../lib/flash.svelte'
  import { avatarImage } from '../lib/image'
  import { askPermission, notifications, supported } from '../lib/notify.svelte'
  import { NICK_TAKEN, nickProblem, normNick } from '@budgiechat/core'
  import { app, setMe } from '../lib/state.svelte'

  const me = $derived(app.me!)
  let name = $state(app.me!.display_name)
  let photoError = $state('')
  let nameError = $state('')
  const photoSaved = flash()
  const nameSaved = flash()
  let nick = $state(app.me!.nick ?? '')
  let nickError = $state('')
  const nickSaved = flash()
  let title = $state(app.me!.title ?? '')
  let titleError = $state('')
  const titleSaved = flash()
  // the server counts code points, so the counter does too: 👨‍💻 is 3
  const titleCount = $derived(Array.from(title.trim()).length)
  let picker: HTMLInputElement

  async function run(action: () => Promise<Me>, say: (error: string) => void) {
    say('')
    try {
      const res = await action()
      setMe(res)
      return true
    } catch (e) {
      say(e instanceof ApiError && e.code === 'nick_taken' ? NICK_TAKEN : errorText(e))
      return false
    }
  }

  const sayPhoto = (e: string) => (photoError = e)

  async function saveName(e: SubmitEvent) {
    e.preventDefault()
    const ok = await run(
      () => api<Me>('PATCH', '/me', { display_name: name }),
      (t) => (nameError = t),
    )
    if (ok) nameSaved.fire()
  }

  async function saveNick(e: SubmitEvent) {
    e.preventDefault()
    const n = normNick(nick)
    nickError = nickProblem(n)
    if (nickError) return
    const ok = await run(
      () => api<Me>('PATCH', '/me', { nick: n }),
      (t) => (nickError = t),
    )
    if (ok) {
      nick = app.me!.nick ?? n
      nickSaved.fire()
    }
  }

  async function saveTitle(e: SubmitEvent) {
    e.preventDefault()
    if (titleCount > 60) {
      titleError = 'Use 60 characters or fewer.'
      return
    }
    const ok = await run(
      () => api<Me>('PATCH', '/me', { title: title.trim() || null }),
      (t) => (titleError = t),
    )
    if (ok) titleSaved.fire()
  }

  async function uploadAvatar(file: File) {
    const limits = me.limits
    const ok = await run(async () => {
      const data = await avatarImage(file, limits['avatar.max_px'], limits['avatar.max_kb'])
      return client.api.putAvatar({ name: 'avatar.jpg', mime: data.type, data })
    }, sayPhoto)
    if (ok) photoSaved.fire()
  }

  let oldPassword = $state('')
  let newPassword = $state('')
  let newField = $state<NewPassword>()
  let changing = $state(false)
  let pwError = $state('')
  let pwSaved = $state('')
  $effect(() => {
    void newPassword
    pwError = ''
  })

  async function savePassword(e: SubmitEvent) {
    e.preventDefault()
    if (!newField!.check()) return
    pwError = ''
    pwSaved = ''
    changing = true
    try {
      await client.auth.changePassword(client.e2e.email(), oldPassword, newPassword)
      oldPassword = newPassword = ''
      pwSaved = 'Password changed. Other devices are logged out.'
    } catch (err) {
      pwError =
        err instanceof ApiError && err.code === 'wrong_password'
          ? 'The current password is wrong.'
          : errorText(err)
    }
    changing = false
  }

  // a new recovery code for my key; the password proves it is me
  let codePassword = $state('')
  let recovery = $state<RecoveryCode>()
  let making = $state(false)
  let codeError = $state('')
  let codeSaved = $state('')

  async function newCode(e: SubmitEvent) {
    e.preventDefault()
    codeError = codeSaved = ''
    making = true
    try {
      await client.auth.newRecoveryCode(client.e2e.email(), codePassword, (c) => recovery!.show(c))
      codePassword = ''
      codeSaved = 'New recovery code saved. The old one no longer works.'
    } catch (err) {
      codeError =
        err instanceof ApiError && err.code === 'wrong_password'
          ? 'The password is wrong.'
          : errorText(err)
    }
    making = false
  }

  async function logout() {
    // also forgets the keys; Clear-Site-Data does it too, where the browser knows it
    await client.logout()
    location.assign('/login')
  }
</script>

<div class="flex-1 overflow-y-auto bg-panel">
  <SettingsHeader tab="profile" />
  <div class="flex max-w-[720px] flex-col px-6 pb-8 max-md:px-4">
    <section class="flex flex-col gap-3.5 border-b border-line py-6">
      <h2 class="text-lg font-bold">Photo</h2>
      <div class="flex flex-wrap items-center gap-5">
        <Avatar userId={me.id} size="lg" presence />
        <div class="flex flex-col gap-2.5">
          <span class="text-sm text-ink-2">{me.email} · {me.role}</span>
          <div class="flex flex-wrap gap-2">
            <SaveButton
              label="Upload a photo"
              saved={photoSaved.on}
              onclick={() => picker.click()}
            />
            {#if me.avatar_url}
              <button
                class="btn"
                onclick={() => run(() => api<Me>('DELETE', '/me/avatar'), sayPhoto)}
              >
                Remove the photo
              </button>
            {/if}
          </div>
          <span class="text-xs text-meta">
            JPEG or PNG. Budgie makes it {me.limits['avatar.max_px']} px or smaller before upload.
          </span>
          {#if photoError}<Problem text={photoError} />{/if}
          <input
            bind:this={picker}
            type="file"
            accept="image/*"
            hidden
            onchange={(e) => {
              const file = e.currentTarget.files?.[0]
              if (file) uploadAvatar(file)
              e.currentTarget.value = ''
            }}
          />
        </div>
      </div>
    </section>

    <section class="border-b border-line py-6">
      <form class="flex flex-col gap-2.5" onsubmit={saveName}>
        <label for="name" class="text-lg font-bold">Name</label>
        <div class="flex flex-wrap gap-2">
          <input
            id="name"
            class="input flex-[1_1_260px]"
            required
            maxlength="80"
            bind:value={name}
          />
          <SaveButton class="h-11 px-5" saved={nameSaved.on} />
        </div>
        <span class="text-xs text-meta">Everyone in the workspace sees this name.</span>
        {#if nameError}<Problem text={nameError} />{/if}
      </form>
    </section>

    <section class="border-b border-line py-6">
      <form class="flex flex-col gap-2.5" onsubmit={saveNick} novalidate>
        <label for="nick" class="text-lg font-bold">Username</label>
        <div class="flex flex-wrap gap-2">
          <div class="relative flex-[1_1_260px]">
            <span
              class="pointer-events-none absolute top-1/2 left-3.5 -translate-y-1/2 text-meta"
              aria-hidden="true">@</span
            >
            <input
              id="nick"
              class="input w-full pl-8"
              autocapitalize="none"
              autocomplete="off"
              spellcheck="false"
              maxlength="15"
              aria-invalid={!!nickError}
              placeholder={me.nick ? '' : 'pick a username'}
              bind:value={() => nick, (v) => (nick = v.replace(/[A-Z]/g, (c) => c.toLowerCase()))}
              oninput={() => (nickError = '')}
            />
          </div>
          <SaveButton class="h-11 px-5" saved={nickSaved.on} />
        </div>
        <span class="text-xs text-meta">
          {me.nick
            ? `People mention you with @${me.nick}. Old mentions keep pointing to you.`
            : 'Pick a username so people can mention you. 2 to 15 characters: a-z, 0-9, . and _'}
        </span>
        {#if nickError}<Problem text={nickError} />{/if}
      </form>
    </section>

    <section class="border-b border-line py-6">
      <form class="flex flex-col gap-2.5" onsubmit={saveTitle} novalidate>
        <label for="title" class="text-lg font-bold">Title</label>
        <div class="flex flex-wrap gap-2">
          <div class="relative flex-[1_1_260px]">
            <input
              id="title"
              class="input w-full pr-24"
              placeholder="e.g. CEO, Developer 🚀"
              aria-describedby="title-count"
              bind:value={title}
              oninput={() => (titleError = '')}
            />
            <span class="absolute top-1/2 right-3 flex -translate-y-1/2 items-center gap-2">
              <span
                id="title-count"
                class={['text-xs', titleCount > 60 ? 'text-error-text' : 'text-meta']}
                >{titleCount} / 60</span
              >
              {#if title}
                <button
                  type="button"
                  class="cursor-pointer rounded-full p-1 text-meta hover:bg-hover"
                  aria-label="Clear the title"
                  onclick={() => (title = '')}><Icon name="x" size={14} /></button
                >
              {/if}
            </span>
          </div>
          <SaveButton class="h-11 px-5" saved={titleSaved.on} />
        </div>
        <span class="text-xs text-meta"
          >Shows on your card, under your name. Leave empty for none.</span
        >
        {#if titleError}<Problem text={titleError} />{/if}
      </form>
    </section>

    <section class="border-b border-line py-6">
      <form class="flex max-w-[420px] flex-col gap-3.5" onsubmit={savePassword}>
        <h2 class="text-lg font-bold">Password</h2>
        <div class="flex flex-col gap-1.5">
          <label for="old-password" class="text-[13px] font-semibold">Current password</label>
          <input
            id="old-password"
            class="input"
            type="password"
            autocomplete="current-password"
            required
            bind:value={oldPassword}
          />
        </div>
        <NewPassword
          bind:this={newField}
          id="new-password"
          label="New password"
          bind:value={newPassword}
        />
        <button class="btn btn-primary h-11 self-start px-5" disabled={changing}
          >{changing ? 'Changing…' : 'Change password'}</button
        >
        {#if pwError}<Problem text={pwError} />{/if}
        {#if pwSaved}<Problem text={pwSaved} done />{/if}
      </form>
    </section>

    {#if active() && myKey()}
      <section class="border-b border-line py-6">
        <form class="flex max-w-[420px] flex-col gap-3.5" onsubmit={newCode}>
          <h2 class="text-lg font-bold">Recovery code</h2>
          <p class="text-sm text-ink-2">
            {e2e.noRecovery ? 'You have no recovery code yet.' : 'A new code replaces the old one.'} With
            it, the Budgie app brings your encrypted messages back after a forgotten password.
          </p>
          <div class="flex flex-col gap-1.5">
            <label for="code-password" class="text-[13px] font-semibold">Password</label>
            <input
              id="code-password"
              class="input"
              type="password"
              autocomplete="current-password"
              required
              bind:value={codePassword}
            />
          </div>
          <button class="btn btn-primary h-11 self-start px-5" disabled={making}
            >{making ? 'Making…' : 'Make a new recovery code'}</button
          >
          {#if codeError}<Problem text={codeError} />{/if}
          {#if codeSaved}<Problem text={codeSaved} done />{/if}
        </form>
        <RecoveryCode bind:this={recovery} />
      </section>
    {/if}

    <DndSettings />

    <section class="flex flex-col gap-3 border-b border-line py-6">
      <div class="flex items-center gap-2.5">
        <h2 class="text-lg font-bold">Notifications in this browser</h2>
        {#if supported}
          <span
            class={[
              'chip',
              notifications.permission === 'granted'
                ? 'bg-ok-bg text-ok-text'
                : 'bg-hover text-ink-2',
            ]}
          >
            {notifications.permission === 'granted'
              ? 'On'
              : notifications.permission === 'denied'
                ? 'Blocked'
                : 'Off'}
          </span>
        {/if}
      </div>
      {#if !supported}
        <p class="text-sm text-ink-2">
          This browser cannot show notifications here (it needs https).
        </p>
      {:else if notifications.permission === 'granted'}
        <p class="text-sm text-ink-2">They show while Budgie is open in a tab.</p>
      {:else if notifications.permission === 'denied'}
        <p class="text-sm text-ink-2">Allow them in the browser's site settings.</p>
      {:else}
        <p class="text-sm text-ink-2">They show while Budgie is open in a tab.</p>
        <div>
          <button class="btn btn-primary" onclick={askPermission}
            ><Icon name="bell" size={18} />Turn on notifications</button
          >
        </div>
      {/if}
    </section>

    {#if me.privacy}<ExportData />{/if}

    <section class="flex flex-col gap-3 pt-6">
      <h2 class="text-lg font-bold">Session</h2>
      <div>
        <button class="btn" onclick={logout}><Icon name="logout" size={18} />Log out</button>
      </div>
    </section>

    {#if me.privacy}
      <section class="mt-6 flex flex-col gap-3.5 border-t border-line pt-6">
        <h2 class="text-lg font-bold">Delete account</h2>
        <p class="text-sm text-ink-2">
          Deletes your account and every message and file you sent here, for everyone.
        </p>
        <DeleteAccount ondone={() => location.assign('/login?deleted')} />
      </section>
    {/if}
  </div>
</div>
