<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onDeactivated, onMounted, ref } from 'vue'
import { Check, ChevronDown } from 'lucide-vue-next'

export interface IosSelectOption {
  value: string | number
  label: string
}

const props = defineProps<{
  modelValue: string | number
  options: IosSelectOption[]
  compact?: boolean
  fullWidth?: boolean
  placeholder?: string
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: string | number): void
  (e: 'change', value: string | number): void
}>()

const open = ref(false)
const triggerEl = ref<HTMLElement | null>(null)
const menuEl = ref<HTMLElement | null>(null)
const menuPos = ref({ left: 0, top: 0, minWidth: 112 })

const selectedLabel = computed(() => {
  const found = props.options.find((o) => o.value === props.modelValue)
  return found ? found.label : (props.placeholder ?? '')
})

function computePosition() {
  if (!triggerEl.value) return
  const rect = triggerEl.value.getBoundingClientRect()
  const estW = Math.max(rect.width, 126)
  const estH = Math.min(260, props.options.length * 32 + 12)
  const pad = 8
  let left = rect.left
  if (left + estW > window.innerWidth - pad) {
    left = Math.max(pad, window.innerWidth - estW - pad)
  }
  const spaceBelow = window.innerHeight - rect.bottom
  const top =
    spaceBelow < estH + pad && rect.top > estH + pad
      ? Math.max(pad, rect.top - estH - 6)
      : Math.min(window.innerHeight - estH - pad, rect.bottom + 6)
  menuPos.value = { left, top, minWidth: estW }
}

async function toggleOpen() {
  if (open.value) {
    open.value = false
    return
  }
  computePosition()
  open.value = true
  await nextTick()
  computePosition()
}

function choose(val: string | number) {
  emit('update:modelValue', val)
  emit('change', val)
  open.value = false
}

function onDocDown(e: MouseEvent) {
  if (!open.value) return
  const target = e.target as Node
  if (triggerEl.value?.contains(target) || menuEl.value?.contains(target)) return
  open.value = false
}

function onKeyDown(e: KeyboardEvent) {
  if (open.value && e.key === 'Escape') open.value = false
}

function onViewportChange() {
  if (open.value) computePosition()
}

onMounted(() => {
  document.addEventListener('mousedown', onDocDown)
  document.addEventListener('keydown', onKeyDown)
  window.addEventListener('resize', onViewportChange)
  window.addEventListener('scroll', onViewportChange, true)
})
onDeactivated(() => { open.value = false })
onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocDown)
  document.removeEventListener('keydown', onKeyDown)
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange, true)
})
</script>

<template>
  <div class="ez-no-drag relative inline-block" :class="fullWidth ? 'w-full' : ''">
    <button
      ref="triggerEl"
      type="button"
      class="ez-ios-select ez-press inline-flex cursor-pointer items-center justify-between gap-1.5 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] font-semibold text-[var(--text-primary)] shadow-2xs transition hover:border-[var(--accent)]"
      :class="[
        compact ? 'px-2 py-0.5 text-[11px]' : 'px-2.5 py-1 text-xs',
        fullWidth ? 'w-full' : '',
        open ? 'border-[var(--accent)] ring-2 ring-[var(--accent-soft)]' : '',
      ]"
      @pointerdown.stop
      @click.stop="toggleOpen"
    >
      <span class="truncate">{{ selectedLabel }}</span>
      <ChevronDown
        class="h-3 w-3 shrink-0 text-[var(--text-muted)] transition-transform duration-200"
        :class="{ 'rotate-180 text-[var(--accent)]': open }"
      />
    </button>

    <Teleport to="body">
      <Transition name="ios-pop">
        <div
          v-if="open"
          ref="menuEl"
          class="ez-card fixed z-[9990] max-h-64 overflow-y-auto p-1"
          :style="{
            left: `${menuPos.left}px`,
            top: `${menuPos.top}px`,
            minWidth: `${menuPos.minWidth}px`,
            boxShadow: 'var(--shadow-popover)',
          }"
          @pointerdown.stop
          @click.stop
        >
          <button
            v-for="opt in options"
            :key="String(opt.value)"
            type="button"
            class="flex w-full cursor-pointer items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium transition"
            :class="
              opt.value === modelValue
                ? 'bg-[var(--accent-soft)] font-semibold text-[var(--accent)]'
                : 'text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]'
            "
            @click="choose(opt.value)"
          >
            <span class="truncate">{{ opt.label }}</span>
            <Check v-if="opt.value === modelValue" class="h-3.5 w-3.5 shrink-0" />
          </button>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>
