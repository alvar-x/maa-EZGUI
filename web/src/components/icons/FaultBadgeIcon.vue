<template>
  <span
    class="inline-flex h-[18px] min-w-[20px] shrink-0 items-center justify-center rounded-full px-1.5 text-[10px] font-bold tabular-nums transition-all duration-200"
    :class="
      count > 0
        ? 'bg-[var(--danger-soft)] text-[var(--danger)] ring-1 ring-inset ring-[var(--danger)]/30'
        : 'bg-[var(--bg-surface-subtle)] text-[var(--text-muted)] ring-1 ring-inset ring-[var(--border-subtle)]'
    "
    :title="count > 0 ? `${count} 条未处理故障` : '当前无未处理故障'"
  >
    <span v-if="count > 0" class="relative mr-1 flex h-1.5 w-1.5 shrink-0">
      <span class="fault-ping absolute inline-flex h-full w-full rounded-full bg-[var(--danger)] opacity-75" />
      <span class="relative inline-flex h-1.5 w-1.5 rounded-full bg-[var(--danger)]" />
    </span>
    <span v-else class="mr-1 inline-flex h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--text-muted)] opacity-55" />
    <span>{{ count > 99 ? '99+' : count }}</span>
  </span>
</template>

<script setup lang="ts">
defineProps<{
  count: number
}>()
</script>

<style scoped>
@keyframes faultPing {
  0% {
    transform: scale(1);
    opacity: 0.75;
  }
  70%,
  100% {
    transform: scale(2.2);
    opacity: 0;
  }
}

.fault-ping {
  animation: faultPing 1.8s cubic-bezier(0, 0, 0.2, 1) infinite;
}

@media (prefers-reduced-motion: reduce) {
  .fault-ping {
    animation: none;
    opacity: 0;
  }
}
</style>
