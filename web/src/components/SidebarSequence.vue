<script setup lang="ts">
import { computed, ref } from 'vue'
import { ChevronUp } from 'lucide-vue-next'
import KaltonIcon from '@/components/KaltonIcon.vue'
import { appState } from '@/core/state'
import { REPEAT_MODE_LABELS, type RepeatMode } from '@/core/types'

defineProps<{
  collapsed: boolean
}>()

const expandedSingleView = ref(false)

const blocks = computed(() => appState.sequencePreview?.sequence.blocks ?? [])
const timeline = computed(() => appState.sequencePreview?.timeline ?? [])
const seqRepeatMode = computed<RepeatMode>(
  () => appState.sequencePreview?.sequence.repeatMode || blocks.value[0]?.repeatMode || 'loop',
)

function modePillClass(mode: RepeatMode): string {
  switch (mode) {
    case 'loop':
      return 'bg-[var(--accent-soft)] text-[var(--accent)]'
    case 'once':
      return 'bg-[var(--warning-soft)] text-[var(--warning)]'
    case 'once_remove':
      return 'bg-[var(--danger-soft)] text-[var(--danger)]'
  }
}

function blockDotColor(kind: string): string {
  switch (kind) {
    case 'daily':
      return 'var(--block-daily)'
    case 'weekly':
      return 'var(--block-weekly)'
    case 'date_schedule':
      return 'var(--block-date)'
    default:
      return 'var(--block-single)'
  }
}
</script>

<template>
  <div v-if="blocks.length > 0" class="border-t border-[var(--border-subtle)] pt-2.5">
    <!-- Expanded Sidebar: Vertical Top-to-Bottom Timeline with Up-Pull Single-Task Expansion -->
    <div v-if="!collapsed" class="space-y-2 px-1">
      <div class="flex items-center justify-between gap-1.5">
        <div class="flex min-w-0 items-center gap-1.5">
          <KaltonIcon class="h-5 w-5" title="生效序列" />
          <span class="truncate text-[10px] font-bold tracking-wide text-[var(--text-secondary)]">生效序列</span>
        </div>

        <div class="flex shrink-0 items-center gap-1">
          <!-- Up-pull button on the LEFT of 循环 badge: expands sequence into individual SingleTasks -->
          <button
            type="button"
            :title="expandedSingleView ? '收起为排班块视图' : '上拉按单次任务完全展开'"
            class="ez-press flex h-5 w-5 cursor-pointer items-center justify-center rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] transition hover:border-[var(--accent)] hover:text-[var(--accent)]"
            @click="expandedSingleView = !expandedSingleView"
          >
            <ChevronUp
              class="h-3 w-3 transition-transform duration-200"
              :class="{ 'rotate-180': expandedSingleView }"
            />
          </button>

          <span class="rounded px-1.5 py-0.5 text-[9.5px] font-semibold" :class="modePillClass(seqRepeatMode)">
            {{ REPEAT_MODE_LABELS[seqRepeatMode] }} · {{ blocks.length }}
          </span>
        </div>
      </div>

      <!-- Compact Block View vs Fully Expanded Single-Task Timeline View -->
      <div
        class="overflow-y-auto pr-0.5 transition-[max-height] duration-300"
        :class="expandedSingleView ? 'max-h-[340px]' : 'max-h-40'"
        style="transition-timing-function: var(--ease-drawer)"
      >
        <div class="relative space-y-2 pl-3">
          <!-- Vertical timeline spine spans full scrollable content height -->
          <div class="pointer-events-none absolute top-3 bottom-3 left-[5px] w-px bg-[var(--border-strong)]" />

          <!-- Fully expanded: every single-task execution point in order -->
          <template v-if="expandedSingleView && timeline.length > 0">
            <div v-for="(pt, idx) in timeline.slice(0, 24)" :key="`${pt.blockId}-${pt.scheduledAt}-${idx}`" class="relative">
              <span
                class="absolute top-2.5 -left-[10.5px] h-2 w-2 rounded-full ring-2 ring-[var(--bg-surface)]"
                :style="{ backgroundColor: blockDotColor(pt.kind) }"
              />
              <div class="ez-card-subtle space-y-0.5 px-2 py-1 text-[11px]">
                <div class="flex items-center justify-between gap-1.5">
                  <span class="truncate font-semibold text-[var(--text-primary)]" :title="pt.taskName">
                    {{ pt.taskName }}
                  </span>
                  <span class="shrink-0 font-mono text-[9.5px] font-medium text-[var(--accent)]">
                    {{ pt.localTime }}
                  </span>
                </div>
                <div class="flex items-center justify-between gap-1 text-[9.5px] text-[var(--text-muted)]">
                  <span class="truncate">{{ pt.blockName }}</span>
                  <span class="shrink-0 font-mono">{{ pt.date.slice(5) }}</span>
                </div>
              </div>
            </div>
          </template>

          <!-- Default compact: block-level summary -->
          <template v-else>
            <div v-for="blk in blocks" :key="blk.id" class="relative">
              <span
                class="absolute top-2.5 -left-[10.5px] h-2 w-2 rounded-full ring-2 ring-[var(--bg-surface)]"
                :style="{ backgroundColor: blockDotColor(blk.kind) }"
              />

              <div class="ez-card-subtle flex items-center justify-between gap-1.5 px-2 py-1 text-[11px]">
                <span class="truncate font-medium text-[var(--text-primary)]" :title="blk.name">{{ blk.name }}</span>
                <span v-if="blk.localTime" class="shrink-0 font-mono text-[9.5px] text-[var(--text-muted)]">
                  {{ blk.localTime }}
                </span>
              </div>
            </div>
          </template>
        </div>
      </div>
    </div>

    <!-- Collapsed Sidebar: Compact vertical indicator dots with hover tooltip -->
    <div v-else class="flex flex-col items-center gap-1.5 py-1">
      <div
        v-for="blk in blocks"
        :key="blk.id"
        class="h-2.5 w-2.5 rounded-full"
        :style="{ backgroundColor: blockDotColor(blk.kind) }"
        :title="`${REPEAT_MODE_LABELS[seqRepeatMode]} · ${blk.name}`"
      />
    </div>
  </div>
</template>
