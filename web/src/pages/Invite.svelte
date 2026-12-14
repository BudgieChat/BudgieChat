<script lang="ts">
  import AuthLayout from '../components/AuthLayout.svelte'
  import NewPassword from '../components/NewPassword.svelte'
  import NickField from '../components/NickField.svelte'
  import Problem from '../components/Problem.svelte'
  import RecoveryCode from '../components/RecoveryCode.svelte'
  import { ApiError, errorText } from '../lib/api'
  import { client } from '../lib/client.svelte'

  let { token }: { token: string } = $props()

  let name = $state('')
  let email = $state('')
  let password = $state('')
  let field = $state<NewPassword>()
  let nickField = $state<NickField>()
  let error = $state('')
  // an old complaint about the password goes once it changes
  $effect(() => {
    void password
    error = ''
  })
  let busy = $state(false)
  let recovery = $state<RecoveryCode>()

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    if (!nickField!.check() || !field!.check()) return
    busy = true
    error = ''
    try {
      // the keys of encrypted messages open with the same password, before the page reloads
      await client.auth.acceptInvite(
        token,
        {
          display_name: name,
          nick: nickField!.nick(),
          email,
          password,
        },
        (c) => recovery!.show(c),
      )
      location.assign('/')
    } catch (err) {
      if (err instanceof ApiError && err.code === 'nick_taken') nickField!.markTaken()
      else error = errorText(err)
      busy = false
    }
  }
</script>

<AuthLayout title="Join Budgie" lead="You were invited. Make your account to join.">
  <form class="flex flex-col gap-[18px]" onsubmit={submit}>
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
    <button class="btn btn-primary h-11 text-sm" disabled={busy}>Join</button>
  </form>
  {#snippet footer()}
    Have an account? <a class="link" href="/login">Log in</a>
  {/snippet}
  <RecoveryCode bind:this={recovery} />
</AuthLayout>
