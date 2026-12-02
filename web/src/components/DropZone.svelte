<script lang="ts">
  import type { Snippet } from 'svelte'
  import { app } from '../lib/state.svelte'
  import Icon from './Icon.svelte'

  // A page part that takes dropped files. While files are dragged over it, a layer
  // says where they go. Without onfiles nothing can be dropped.
  let {
    label,
    target,
    onfiles,
    children,
  }: {
    label: string
    target: string
    onfiles?: (files: FileList) => void
    children: Snippet
  } = $props()

  let depth = $state(0) // enter and leave fire for every child the drag crosses
  const limits = $derived(app.me!.limits)
  const files = (e: DragEvent) => !!onfiles && !!e.dataTransfer?.types.includes('Files')
</script>

<section
  class="relative flex min-h-0 flex-1 flex-col"
  aria-label={label}
  ondragenter={(e) => files(e) && depth++}
  ondragleave={(e) => files(e) && (depth = Math.max(0, depth - 1))}
  ondragover={(e) => e.preventDefault()}
  ondrop={(e) => {
    e.preventDefault()
    depth = 0
    if (onfiles && e.dataTransfer?.files.length) onfiles(e.dataTransfer.files)
  }}
>
  {@render children()}
  {#if depth > 0}
    <div
      class="pointer-events-none absolute inset-2.5 z-20 flex flex-col items-center justify-center gap-2 rounded-[14px] border-2 border-dashed border-accent bg-mine/92 text-accent"
    >
      <Icon name="upload" size={36} />
      <p class="text-lg font-bold">Drop to attach to {target}</p>
      <p class="text-xs text-ink-2">
        Up to {limits['upload.max_files_per_message']} files, {limits['upload.max_file_mb']} MB each
      </p>
    </div>
  {/if}
</section>
