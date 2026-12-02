<script lang="ts">
  // A file of an encrypted message. The server keeps only an encrypted blob; it
  // is fetched and decrypted here. Photos show at once, other files on a click.
  import { fileURL } from '../lib/api'
  import { openFile, type SealedFile } from '../lib/e2e.svelte'
  import { formatSize, INLINE_IMAGES } from '@budgiechat/core'
  import Icon from './Icon.svelte'

  let { f }: { f: SealedFile } = $props()

  const image = $derived(INLINE_IMAGES.includes(f.mime))
  let url = $state('')
  let error = $state('')
  let busy = $state(false)

  async function load(): Promise<string> {
    if (url) return url
    busy = true
    try {
      const res = await fetch(fileURL(f.id))
      const data = res.ok ? await openFile(new Uint8Array(await res.arrayBuffer()), f) : null
      if (!data) throw new Error()
      url = URL.createObjectURL(
        new Blob([data as BlobPart], { type: image ? f.mime : 'application/octet-stream' }),
      )
    } catch {
      error = 'Could not open the file.'
    }
    busy = false
    return url
  }

  async function download() {
    const u = await load()
    if (!u) return
    const a = document.createElement('a')
    a.href = u
    a.download = f.name
    a.click()
  }

  $effect(() => {
    if (image) void load()
  })
  $effect(() => () => {
    if (url) URL.revokeObjectURL(url)
  })
</script>

{#if image && url}
  <a class="mt-2 self-start" href={url} target="_blank" rel="noopener">
    <img src={url} alt={f.name} class="max-h-72 max-w-full rounded-xl border border-line" />
  </a>
{:else}
  <button
    class="mt-2 flex h-14 w-[340px] max-w-full cursor-pointer items-center gap-3 rounded-[14px] border border-edge bg-white px-3.5 text-left text-ink hover:bg-hover"
    onclick={download}
    disabled={busy}
  >
    <span class="flex size-9 items-center justify-center rounded-[10px] bg-hover">
      <Icon name={error ? 'alert' : 'file'} />
    </span>
    <span class="flex min-w-0 flex-1 flex-col">
      <span class="truncate text-[13px] font-semibold">{f.name}</span>
      <span class="text-xs text-meta">{error || (busy ? 'Decrypting…' : formatSize(f.size))}</span>
    </span>
    <Icon name="download" class="text-ink-2" />
  </button>
{/if}
