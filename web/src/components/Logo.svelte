<script lang="ts">
  let { big = false }: { big?: boolean } = $props()
</script>

<span class="flex items-center gap-3">
  <span
    aria-hidden="true"
    class="flex items-center justify-center bg-accent font-bold text-white {big
      ? 'size-10 rounded-xl text-[22px]'
      : 'size-8 rounded-[11px] text-lg'}">B</span
  >
  <span class="font-bold tracking-tight {big ? 'text-[22px]' : 'text-xl max-md:text-[22px]'}"
    >Budgie</span
  >
</span>
