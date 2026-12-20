<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'

export interface ContextMenuItem {
  id: string
  label: string
  disabled?: boolean
  danger?: boolean
}

const props = defineProps<{
  visible: boolean
  x: number
  y: number
  items: ContextMenuItem[]
}>()

const emit = defineEmits<{
  (e: 'select', id: string): void
  (e: 'close'): void
}>()

const menuStyle = computed(() => {
  const maxW = typeof window !== 'undefined' ? window.innerWidth : 1200
  const maxH = typeof window !== 'undefined' ? window.innerHeight : 800
  return {
    left: `${Math.max(8, Math.min(props.x, maxW - 180))}px`,
    top: `${Math.max(8, Math.min(props.y, maxH - 220))}px`,
    boxShadow: 'var(--shadow-popover)',
  }
})

function onWindowClick() {
  if (props.visible) emit('close')
}
function onKeyDown(e: KeyboardEvent) {
  if (props.visible && e.key === 'Escape') emit('close')
}

onMounted(() => {
  window.addEventListener('click', onWindowClick)
  window.addEventListener('keydown', onKeyDown)
})
onBeforeUnmount(() => {
  window.removeEventListener('click', onWindowClick)
  window.removeEventListener('keydown', onKeyDown)
})
</script>

<template>
  <Transition name="ios-pop">
    <div
      v-if="visible"
      class="ez-card fixed z-50 min-w-[152px] p-1.5 backdrop-blur-md"
      :style="menuStyle"
      @click.stop
    >
      <button
        v-for="item in items"
        :key="item.id"
        type="button"
        :disabled="item.disabled"
        class="flex w-full items-center justify-between rounded-lg px-2.5 py-2 text-left text-xs font-medium transition"
        :class="
          item.disabled
            ? 'cursor-not-allowed text-[var(--text-muted)] opacity-50'
            : item.danger
              ? 'cursor-pointer text-[var(--danger)] hover:bg-[var(--danger-soft)]'
              : 'cursor-pointer text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]'
        "
        @click="!item.disabled && (emit('select', item.id), emit('close'))"
      >
        <span>{{ item.label }}</span>
        <span v-if="item.disabled" class="text-[10px]">仅单次</span>
      </button>
    </div>
  </Transition>
</template>
