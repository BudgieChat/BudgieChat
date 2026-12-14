<script lang="ts">
  import AuthLayout from '../components/AuthLayout.svelte'
  import Problem from '../components/Problem.svelte'
  import RecoveryCode from '../components/RecoveryCode.svelte'
  import NewPassword from '../components/NewPassword.svelte'
  import NickField from '../components/NickField.svelte'
  import { ApiError, errorText } from '../lib/api'
  import { client } from '../lib/client.svelte'

  // The first run: makes the workspace and its first admin. It works only once.
  let workspace = $state('')
  let name = $state('')
  let email = $state('')
  let password = $state('')
  let field = $state<NewPassword>()
  let nickField = $state<NickField>()
  let code = $state('')
  let error = $state('')
  // an old complaint about the password goes once it changes
  $effect(() => {
    void password
    error = ''
  })
  let done = $state(false)
  let busy = $state(false)
  let recovery = $state<RecoveryCode>()

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    if (!nickField!.check() || !field!.check()) return
    busy = true
    error = ''
    try {
      await client.auth.setup(
        {
          workspace_name: workspace,
          display_name: name,
          nick: nickField!.nick(),
          email,
          setup_code: code,
          password,
        },
        (c) => recovery!.show(c),
      )
      location.assign('/')
    } catch (err) {
      if (err instanceof ApiError && err.code === 'already_set_up') done = true
      else if (err instanceof ApiError && err.code === 'nick_taken') nickField!.markTaken()
      else error = errorText(err)
      busy = false
    }
  }
</script>

<AuthLayout title="Set up Budgie" lead="Make the workspace and its first admin. This works once.">
  {#if done}
    <p>This server is already set up.</p>
    <a class="btn btn-primary h-11" href="/login">Go to log in</a>
  {:else}
    <form class="flex flex-col gap-[18px]" onsubmit={submit}>
      <div class="flex flex-col gap-1.5">
        <label for="code" class="text-[13px] font-semibold">Setup code</label>
        <input
          id="code"
          class="input"
          autocomplete="off"
          spellcheck="false"
          required
          maxlength="64"
          bind:value={code}
        />
        <span class="text-[13px] text-meta">The server writes it to its log when it starts.</span>
      </div>
      <div class="flex flex-col gap-1.5">
        <label for="workspace" class="text-[13px] font-semibold">Workspace name</label>
        <input id="workspace" class="input" required maxlength="80" bind:value={workspace} />
      </div>
      <div class="flex flex-col gap-1.5">
        <label for="name" class="text-[13px] font-semibold">Your name</label>
        <input
          id="name"
          class="input"
          autocomplete="name"
          required
          maxlength="80"
          bind:value={name}
        />
      </div>
      <NickField bind:this={nickField} {name} />
      <div class="flex flex-col gap-1.5">
        <label for="email" class="text-[13px] font-semibold">Email</label>
        <input
          id="email"
          class="input"
          type="email"
          autocomplete="email"
          required
          bind:value={email}
        />
      </div>
      <NewPassword bind:this={field} bind:value={password} />
      {#if error}<Problem text={error} />{/if}
      <button class="btn btn-primary h-11 text-sm" disabled={busy}>Create the workspace</button>
    </form>
  {/if}
  <RecoveryCode bind:this={recovery} />
</AuthLayout>
