<script lang="ts">
  import AuthLayout from '../components/AuthLayout.svelte'
  import NewPassword from '../components/NewPassword.svelte'
  import Problem from '../components/Problem.svelte'
  import { errorText } from '../lib/api'
  import { client } from '../lib/client.svelte'

  // A reset link from an admin or the server: pick a new password and log in.
  let { token }: { token: string } = $props()

  let password = $state('')
  let field = $state<NewPassword>()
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
      await client.auth.resetPassword(token, password)
      location.assign('/')
    } catch (err) {
      error = errorText(err)
      busy = false
    }
  }
</script>

<AuthLayout
  title="New password"
  lead="Pick a new password. You are logged out on every other device. Older encrypted messages stay locked until the people you talked with give them back."
>
  <form class="flex flex-col gap-[18px]" onsubmit={submit}>
    <NewPassword bind:this={field} bind:value={password} />
    {#if error}<Problem text={error} />{/if}
    <button class="btn btn-primary h-11 text-sm" disabled={busy}>Save and log in</button>
  </form>
</AuthLayout>
