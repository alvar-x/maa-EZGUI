<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import type { CollapsedChainNode, SequenceBlockKind } from '@/core/types'
import IosTimePicker from '@/components/IosTimePicker.vue'

export interface PickUpEvent {
  clientX: number
  clientY: number
  offsetX: number
  offsetY: number
  sourceRect: { left: number; top: number; width: number; height: number }
  timeLabel: string
}

export interface EditableSlotItem {
  id: string
  time: string
  label: string
  overridden?: boolean
  tone?: 'single' | 'daily' | 'weekly'
}

const props = defineProps<{
  id: string
  kind: SequenceBlockKind
  name: string
  timeLabel: string
  chain: CollapsedChainNode[]
  dimmed?: boolean
  hybridRatio?: number
  editableTime?: boolean
  editableSlots?: EditableSlotItem[] // per-instance editable times for deployed daily blocks
  dragging?: boolean
  landing?: boolean
}>()

const emit = defineEmits<{
  (e: 'time-change', val: string): void
  (e: 'slot-time-change', ev: { slotId: string; time: string }): void
  (e: 'pick-up', ev: PickUpEvent): void
  (e: 'context-menu', ev: { x: number; y: number }): void
}>()

const cardEl = ref<HTMLElement | null>(null)
const expanded = ref(false)
let longPressTimer: ReturnType<typeof setTimeout> | null = null
let pendingPointer: {
  pointerId: number
  startX: number
  startY: number
  rect: DOMRect
} | null = null

const accentStyle = computed(() => {
  if (props.dimmed) {
    return {
      borderColor: 'var(--border-subtle)',
      background: 'var(--bg-surface-hover)',
    }
  }
  if (props.hybridRatio && props.hybridRatio > 0 && props.hybridRatio < 1) {
    const singlePct = Math.round(props.hybridRatio * 100)
    const dailyPct = 100 - singlePct
    return {
      borderColor: 'var(--block-daily)',
      background: `linear-gradient(110deg, var(--block-daily-soft) 0% ${dailyPct}%, var(--block-single-soft) ${dailyPct}% 100%)`,
    }
  }
  const colorMap: Record<SequenceBlockKind, { border: string; bg: string }> = {
    single: { border: 'var(--block-single)', bg: 'var(--block-single-soft)' },
    daily: { border: 'var(--block-daily)', bg: 'var(--block-daily-soft)' },
    weekly: { border: 'var(--block-weekly)', bg: 'var(--block-weekly-soft)' },
    date_schedule: { border: 'var(--block-date)', bg: 'var(--block-date-soft)' },
  }
  const c = colorMap[props.kind] ?? colorMap.single
  return {
    borderColor: c.border,
    background: c.bg,
  }
})

function onContextMenu(e: MouseEvent) {
  e.preventDefault()
  cancelPendingPointer()
  emit('context-menu', { x: e.clientX, y: e.clientY })
}

function isInteractiveTarget(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false
  return Boolean(target.closest('button, input, select, textarea, a, .ez-no-drag'))
}

function onPointerDown(e: PointerEvent) {
  if (e.button !== 0 || isInteractiveTarget(e.target) || !cardEl.value) return
  cancelPendingPointer()

  const rect = cardEl.value.getBoundingClientRect()
  pendingPointer = {
    pointerId: e.pointerId,
    startX: e.clientX,
    startY: e.clientY,
    rect,
  }

  if (e.pointerType === 'touch') {
    const cx = e.clientX
    const cy = e.clientY
    longPressTimer = setTimeout(() => {
      cancelPendingPointer()
      emit('context-menu', { x: cx, y: cy })
    }, 250)
  }

  window.addEventListener('pointermove', onPendingMove, { passive: false })
  window.addEventListener('pointerup', onPendingUp)
  window.addEventListener('pointercancel', cancelPendingPointer)
}

function onPendingUp(e: PointerEvent) {
  if (!pendingPointer || e.pointerId !== pendingPointer.pointerId) return
  cancelPendingPointer()
  expanded.value = !expanded.value
}

function onPendingMove(e: PointerEvent) {
  if (!pendingPointer || e.pointerId !== pendingPointer.pointerId) return
  const dx = e.clientX - pendingPointer.startX
  const dy = e.clientY - pendingPointer.startY
  if (Math.hypot(dx, dy) < 3) return

  e.preventDefault()
  const rect = pendingPointer.rect
  const offsetX = Math.max(12, Math.min(rect.width - 12, pendingPointer.startX - rect.left))
  const offsetY = Math.max(12, Math.min(rect.height - 12, pendingPointer.startY - rect.top))
  cancelPendingPointer()
  emit('pick-up', {
    clientX: e.clientX,
    clientY: e.clientY,
    offsetX,
    offsetY,
    sourceRect: { left: rect.left, top: rect.top, width: rect.width, height: rect.height },
    timeLabel: props.timeLabel || '00:00',
  })
}

function cancelLongPress() {
  if (longPressTimer) {
    clearTimeout(longPressTimer)
    longPressTimer = null
  }
}

function cancelPendingPointer() {
  cancelLongPress()
  pendingPointer = null
  window.removeEventListener('pointermove', onPendingMove)
  window.removeEventListener('pointerup', onPendingUp)
  window.removeEventListener('pointercancel', cancelPendingPointer)
}

onBeforeUnmount(cancelPendingPointer)
</script>

<template>
  <!-- Unified 1:2 height:width rounded card (ENTIRE box is draggable except explicit buttons!) -->
  <div
    ref="cardEl"
    class="group relative flex touch-none select-none items-stretch rounded-xl border transition-[opacity,transform,box-shadow] duration-200"
    :class="[
      expanded ? 'min-w-[260px] max-w-full' : 'h-[66px] w-[132px]',
      landing
        ? 'opacity-0'
        : dragging
          ? 'scale-[0.95] opacity-35'
          : dimmed
            ? 'opacity-55 grayscale cursor-grab hover:opacity-80'
            : 'cursor-grab active:cursor-grabbing hover:shadow-md',
    ]"
    :style="accentStyle"
    @pointerdown="onPointerDown"
    @contextmenu="onContextMenu"
  >
    <!-- Core 1:2 Compact Body: Name + Time (no blanket pointer-stop wrapper!) -->
    <div class="flex min-w-0 flex-1 flex-col justify-between px-2.5 py-2">
      <div class="truncate text-xs font-bold text-[var(--text-primary)]" :title="name">
        {{ name }}
      </div>

      <div class="flex items-center gap-1">
        <IosTimePicker
          v-if="editableTime"
          :model-value="timeLabel"
          :saved-once="Boolean(timeLabel)"
          :placeholder="timeLabel || '00:00'"
          compact
          @save="emit('time-change', $event)"
        />
        <span
          v-else
          class="pointer-events-none inline-block truncate rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)]/80 px-1.5 py-0.5 font-mono text-[10px] font-medium text-[var(--text-secondary)]"
        >
          {{ timeLabel || '00:00' }}
        </span>
      </div>
    </div>

    <!-- Horizontal Expanded Chain (or Editable Instance Slots for deployed DailyTasks) -->
    <div
      v-if="expanded"
      class="flex max-w-[360px] items-center gap-1.5 overflow-x-auto border-l border-[var(--border-subtle)] px-2.5 py-1.5 text-[11px]"
    >
      <template v-if="editableSlots && editableSlots.length > 0">
        <template v-for="(slot, i) in editableSlots" :key="slot.id">
          <div
            class="flex shrink-0 flex-col items-center gap-0.5 rounded-md border px-2 py-1 text-center shadow-xs"
            :class="
              slot.tone === 'weekly'
                ? 'border-[var(--block-weekly)]/45 bg-[var(--block-weekly-soft)]'
                : slot.tone === 'daily'
                  ? 'border-[var(--block-daily)]/45 bg-[var(--block-daily-soft)]'
                  : slot.tone === 'single'
                    ? 'border-[var(--block-single)]/45 bg-[var(--block-single-soft)]'
                    : 'border-transparent bg-[var(--bg-surface)]/85'
            "
          >
            <IosTimePicker
              :model-value="slot.time"
              :saved-once="true"
              compact
              @save="emit('slot-time-change', { slotId: slot.id, time: $event })"
            />
            <div class="flex items-center gap-1 font-semibold text-[var(--text-primary)]">
              <span>{{ slot.label }}</span>
              <span
                v-if="slot.overridden"
                title="仅对当前部署实例生效的时间微调"
                class="h-1.5 w-1.5 rounded-full bg-[var(--accent)]"
              />
            </div>
          </div>
          <span v-if="i < editableSlots.length - 1" class="shrink-0 text-[10px] text-[var(--text-muted)]">→</span>
        </template>
      </template>

      <template v-else>
        <template v-for="(node, i) in chain" :key="i">
          <div class="shrink-0 rounded-md bg-[var(--bg-surface)]/85 px-2 py-1 text-center shadow-xs">
            <div v-if="node.times.length > 0" class="font-mono text-[9.5px] leading-tight text-[var(--text-muted)]">
              {{ node.times.join(' / ') }}
            </div>
            <div class="font-semibold text-[var(--text-primary)]">{{ node.label }}</div>
          </div>
          <span v-if="i < chain.length - 1" class="shrink-0 text-[10px] text-[var(--text-muted)]">→</span>
        </template>
        <span v-if="chain.length === 0" class="text-[10px] text-[var(--text-muted)]">暂无步骤</span>
      </template>
    </div>
  </div>
</template>
