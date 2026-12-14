<script lang="ts">
  import AuthLayout from '../components/AuthLayout.svelte'
  import NewPassword from '../components/NewPassword.svelte'
  import Problem from '../components/Problem.svelte'
  import RecoveryCode from '../components/RecoveryCode.svelte'
  import { errorText } from '../lib/api'
  import { client } from '../lib/client.svelte'

  // A reset link from an admin or the server. The web never asks for the recovery
  // code: whoever serves this page could read it. Going on here makes a new key.
  let { token }: { token: string } = $props()

  let email = $state('')
  let password = $state('')
  let field = $state<NewPassword>()
  let recovery = $state<RecoveryCode>()
  let error = $state('')
  // an old complaint about the password goes once it changes
  $effect(() => {
    void password
    error = ''
  })
  let busy = $state(false)

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    if (!field!.check()) return
    busy = true
    error = ''
    try {
      await client.auth.resetPassword(token, email, password, (c) => recovery!.show(c))
      location.assign('/')
    } catch (err) {
      error = errorText(err)
      busy = false
    }
  }
</script>

<AuthLayout
  title="New password"
  lead="To keep your encrypted messages, paste this link into the Budgie app and enter your recovery code there."
>
  <p class="leading-normal text-ink-2">
    If you go on here, you get a new key and a new recovery code. Your older encrypted messages stay
    readable only on a device that still has your old key, and the people you talk with see that
    your security code changed. You are logged out on every other device.
  </p>
  <form class="flex flex-col gap-[18px]" onsubmit={submit}>
    <div class="flex flex-col gap-1.5">
      <label for="email" class="text-[13px] font-semibold">Your email</label>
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
    <button class="btn btn-primary h-11 text-sm" disabled={busy}>Save and log in</button>
  </form>
  <RecoveryCode bind:this={recovery} />
</AuthLayout>
