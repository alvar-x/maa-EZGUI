<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import { Clock } from 'lucide-vue-next'

const props = defineProps<{
  modelValue: string // "" or "HH:MM"
  savedOnce?: boolean
  placeholder?: string
  compact?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'save', value: string): void
}>()

const open = ref(false)
const triggerEl = ref<HTMLElement | null>(null)
const panelEl = ref<HTMLElement | null>(null)
const draftHour = ref(0)
const draftMin = ref(0)
const hasExplicitSave = ref(Boolean(props.savedOnce))
const panelPos = ref({ left: 0, top: 0 })

watch(
  () => [props.savedOnce, props.modelValue] as const,
  ([saved]) => {
    hasExplicitSave.value = Boolean(saved)
  },
)

const hours = Array.from({ length: 24 }, (_, i) => i)
const minutes = Array.from({ length: 60 }, (_, i) => i)

const buttonLabel = computed(() => {
  if (hasExplicitSave.value && props.modelValue) {
    return props.modelValue
  }
  return props.placeholder ?? '时间设置'
})

function computePosition() {
  if (!triggerEl.value) return
  const rect = triggerEl.value.getBoundingClientRect()
  const panelW = 224
  const panelH = 248
  const pad = 8
  let left = rect.left
  if (left + panelW > window.innerWidth - pad) {
    left = Math.max(pad, window.innerWidth - panelW - pad)
  }
  const spaceBelow = window.innerHeight - rect.bottom
  const preferAbove = !props.compact || (spaceBelow < panelH + pad && rect.top > panelH + pad)
  const top = preferAbove ? Math.max(pad, rect.top - panelH - 6) : Math.min(window.innerHeight - panelH - pad, rect.bottom + 6)
  panelPos.value = { left, top }
}

async function openPicker() {
  const [hStr, mStr] = (props.modelValue || '00:00').split(':')
  draftHour.value = Math.min(23, Math.max(0, parseInt(hStr || '0', 10) || 0))
  draftMin.value = Math.min(59, Math.max(0, parseInt(mStr || '0', 10) || 0))
  computePosition()
  open.value = true
  await nextTick()
  computePosition()
}

function saveAndClose() {
  const formatted = `${String(draftHour.value).padStart(2, '0')}:${String(draftMin.value).padStart(2, '0')}`
  hasExplicitSave.value = true
  emit('update:modelValue', formatted)
  emit('save', formatted)
  open.value = false
}

function cancelClose() {
  open.value = false
}

function onDocPointerDown(e: MouseEvent) {
  if (!open.value) return
  const target = e.target as Node
  if (triggerEl.value?.contains(target) || panelEl.value?.contains(target)) return
  cancelClose()
}

function onKeyDown(e: KeyboardEvent) {
  if (open.value && e.key === 'Escape') {
    cancelClose()
  }
}

function onViewportChange() {
  if (open.value) computePosition()
}

onMounted(() => {
  document.addEventListener('mousedown', onDocPointerDown)
  document.addEventListener('keydown', onKeyDown)
  window.addEventListener('resize', onViewportChange)
  window.addEventListener('scroll', onViewportChange, true)
})
onDeactivated(cancelClose)
onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocPointerDown)
  document.removeEventListener('keydown', onKeyDown)
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange, true)
})
</script>

<template>
  <div class="ez-no-drag relative inline-block" :class="compact ? '' : 'w-full'">
    <!-- Trigger Button -->
    <button
      ref="triggerEl"
      type="button"
      class="ez-press inline-flex cursor-pointer items-center justify-center gap-1.5 font-semibold transition"
      :class="
        compact
          ? 'rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-0.5 font-mono text-[11px] text-[var(--text-primary)] shadow-2xs hover:border-[var(--accent)]'
          : 'w-full rounded-[var(--radius-control)] bg-[var(--accent)] py-2 text-xs text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]'
      "
      @pointerdown.stop
      @click.stop="open ? cancelClose() : openPicker()"
    >
      <Clock class="h-3.5 w-3.5 shrink-0" />
      <span class="tabular-nums">{{ buttonLabel }}</span>
    </button>

    <!-- Teleported iOS Alarm Picker Card (never clipped by overflow:hidden ancestors) -->
    <Teleport to="body">
      <Transition name="ios-pop">
        <div
          v-if="open"
          ref="panelEl"
          class="ez-card fixed z-[9990] w-56 p-3"
          :style="{
            left: `${panelPos.left}px`,
            top: `${panelPos.top}px`,
            boxShadow: 'var(--shadow-popover)',
          }"
          @pointerdown.stop
          @click.stop
        >
          <div class="mb-2 flex items-center justify-between text-[11px] font-semibold text-[var(--text-secondary)]">
            <span>时 (00-23)</span>
            <span class="font-mono text-sm font-bold tabular-nums text-[var(--accent)]">
              {{ String(draftHour).padStart(2, '0') }}:{{ String(draftMin).padStart(2, '0') }}
            </span>
            <span>分 (00-59)</span>
          </div>

          <div class="grid grid-cols-2 gap-2">
            <div class="h-36 overflow-y-auto rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-1 snap-y">
              <button
                v-for="h in hours"
                :key="h"
                type="button"
                class="block w-full snap-center cursor-pointer rounded-md py-1 text-center font-mono text-xs tabular-nums transition"
                :class="
                  draftHour === h
                    ? 'bg-[var(--accent)] font-bold text-[var(--accent-fg)]'
                    : 'text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]'
                "
                @click="draftHour = h"
              >
                {{ String(h).padStart(2, '0') }}
              </button>
            </div>

            <div class="h-36 overflow-y-auto rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-1 snap-y">
              <button
                v-for="m in minutes"
                :key="m"
                type="button"
                class="block w-full snap-center cursor-pointer rounded-md py-1 text-center font-mono text-xs tabular-nums transition"
                :class="
                  draftMin === m
                    ? 'bg-[var(--accent)] font-bold text-[var(--accent-fg)]'
                    : 'text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]'
                "
                @click="draftMin = m"
              >
                {{ String(m).padStart(2, '0') }}
              </button>
            </div>
          </div>

          <div class="mt-2.5 flex gap-1.5">
            <button
              type="button"
              class="ez-press flex-1 cursor-pointer rounded-lg bg-[var(--accent)] py-1.5 text-xs font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
              @click="saveAndClose"
            >
              保存
            </button>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>
