<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ChevronDown } from 'lucide-vue-next'
import { appState } from '@/core/state'
import SidebarSequence from './SidebarSequence.vue'

const route = useRoute()
const root = ref<HTMLElement>()
const trigger = ref<HTMLButtonElement>()
const open = ref(false)
const progress = computed(() => appState.overview?.liveProgress)
const queued = computed(() => appState.overview?.queuedCount ?? 0)
const blockCount = computed(() => appState.sequencePreview?.sequence.blocks.length ?? 0)
const phase = computed(() => {
  switch (appState.overview?.device.operation) {
    case 'prelaunch': return '启动中…'
    case 'recovering': return '恢复中…'
    case 'cancelling': return '取消中…'
    case 'running': return '运行中'
    default: return progress.value ? '运行中' : ''
  }
})
const sequenceDotColor = computed(() => {
  if (phase.value) return 'var(--accent)'
  return blockCount.value > 0 ? 'var(--success)' : 'var(--text-muted)'
})
const label = computed(() => {
  if (!phase.value) return blockCount.value ? `生效序列 · ${blockCount.value}` : '空闲'
  return phase.value === '运行中' && progress.value?.displayName ? progress.value.displayName : phase.value
})

watch(() => route.path, () => { open.value = false })
watch(open, (visible, _, onCleanup) => {
  if (!visible) return
  function outside(event: PointerEvent) {
    if (!root.value?.contains(event.target as Node)) open.value = false
  }
  function escape(event: KeyboardEvent) {
    if (event.key !== 'Escape') return
    open.value = false
    trigger.value?.focus()
  }
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('keydown', escape)
  onCleanup(() => {
    document.removeEventListener('pointerdown', outside, true)
    document.removeEventListener('keydown', escape)
  })
})
</script>

<template>
  <div ref="root" class="ml-auto min-w-0 max-w-1/2">
    <button
      ref="trigger"
      type="button"
      aria-controls="mobile-task-status"
      :aria-expanded="open"
      :aria-label="`任务与生效序列，${label}`"
      class="ez-press flex h-8 max-w-full cursor-pointer items-center gap-1.5 rounded-full px-2.5 text-[11px] font-semibold"
      :class="phase || open ? 'bg-[var(--accent-soft)] text-[var(--accent)]' : 'bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)]'"
      @click="open = !open"
    >
      <span
        class="h-1.5 w-1.5 shrink-0 rounded-full"
        :class="{ 'motion-safe:animate-pulse': phase }"
        :style="{ backgroundColor: sequenceDotColor }"
      />
      <span class="min-w-0 truncate">{{ label }}</span>
      <ChevronDown class="h-3 w-3 shrink-0 transition-transform" :class="{ 'rotate-180': open }" />
    </button>
    <Transition name="ios-pop">
      <section
        v-if="open"
        id="mobile-task-status"
        aria-label="任务与生效序列"
        class="ez-card absolute inset-x-3 top-full z-40 mt-2 max-h-[calc(100dvh-8rem)] origin-top overflow-y-auto overscroll-contain p-3 text-xs"
        style="box-shadow: var(--shadow-popover)"
      >
        <div v-if="phase || queued || progress" class="mb-2.5 space-y-1.5 border-b border-[var(--border-subtle)] pb-2.5">
          <div class="flex items-center gap-2 text-[var(--text-secondary)]">
            <span
              class="h-2 w-2 shrink-0 rounded-full"
              :class="{ 'motion-safe:animate-pulse': phase }"
              :style="{ backgroundColor: sequenceDotColor }"
            />
            <span class="font-medium text-[var(--accent)]">{{ phase || '排队等待' }}</span>
            <span v-if="queued" class="ml-auto text-[var(--warning)]">排队 {{ queued }} 项</span>
          </div>
          <div v-if="progress" class="flex items-center gap-2">
            <span class="min-w-0 truncate font-semibold">{{ progress.taskName }}</span>
            <span class="min-w-0 truncate text-[var(--text-secondary)]">{{ progress.displayName }}</span>
            <span v-if="progress.ordinal && progress.totalSteps" class="ml-auto shrink-0 tabular-nums">
              {{ progress.ordinal }}/{{ progress.totalSteps }}
            </span>
          </div>
        </div>
        <SidebarSequence v-if="blockCount" :collapsed="false" />
        <p v-else class="text-[var(--text-muted)]">暂无生效序列</p>
      </section>
    </Transition>
  </div>
</template>
