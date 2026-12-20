<script setup lang="ts">
const props = withDefaults(
  defineProps<{
    modelValue: boolean
    label?: string
    labelPosition?: 'left' | 'right'
    size?: 'sm' | 'md'
    disabled?: boolean
    decorative?: boolean
  }>(),
  {
    label: '',
    labelPosition: 'right',
    size: 'md',
    disabled: false,
    decorative: false,
  },
)

const emit = defineEmits<{
  (e: 'update:modelValue', value: boolean): void
}>()

function toggle() {
  if (props.disabled || props.decorative) return
  emit('update:modelValue', !props.modelValue)
}
</script>

<template>
  <!-- Decorative mode: embed inside an existing clickable <button> row without nesting buttons -->
  <span
    v-if="decorative"
    aria-hidden="true"
    class="inline-flex shrink-0 items-center justify-center rounded-[5px] border transition-colors duration-200"
    :class="[
      size === 'sm' ? 'h-4 w-4' : 'h-[18px] w-[18px]',
      modelValue
        ? 'border-[var(--accent)] bg-[var(--accent)] text-[var(--accent-fg)]'
        : 'border-[var(--border-strong)] bg-transparent text-transparent',
    ]"
  >
    <svg
      viewBox="0 0 14 14"
      :class="size === 'sm' ? 'h-2.5 w-2.5' : 'h-3 w-3'"
      class="fill-none stroke-current"
      stroke-width="2.2"
      stroke-linecap="round"
      stroke-linejoin="round"
    >
      <path
        d="M2.5 7.3 L5.6 10.4 L11.5 3.6"
        pathLength="1"
        class="ez-check-path"
        :class="{ 'is-checked': modelValue }"
      />
    </svg>
  </span>

  <!-- Interactive default checkbox control with animated L->R draw / R->L erase checkmark -->
  <button
    v-else
    type="button"
    role="checkbox"
    :aria-checked="modelValue"
    :disabled="disabled"
    class="ez-press inline-flex shrink-0 cursor-pointer items-center gap-1.5 select-none text-[11px] text-[var(--text-secondary)] transition hover:text-[var(--text-primary)] disabled:cursor-not-allowed disabled:opacity-50"
    @click="toggle"
  >
    <span v-if="label && labelPosition === 'left'">{{ label }}</span>
    <span
      class="inline-flex shrink-0 items-center justify-center rounded-[5px] border transition-colors duration-200"
      :class="[
        size === 'sm' ? 'h-4 w-4' : 'h-[18px] w-[18px]',
        modelValue
          ? 'border-[var(--accent)] bg-[var(--accent)] text-[var(--accent-fg)]'
          : 'border-[var(--border-strong)] bg-transparent text-transparent',
      ]"
    >
      <svg
        viewBox="0 0 14 14"
        :class="size === 'sm' ? 'h-2.5 w-2.5' : 'h-3 w-3'"
        class="fill-none stroke-current"
        stroke-width="2.2"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path
          d="M2.5 7.3 L5.6 10.4 L11.5 3.6"
          pathLength="1"
          class="ez-check-path"
          :class="{ 'is-checked': modelValue }"
        />
      </svg>
    </span>
    <span v-if="label && labelPosition === 'right'">{{ label }}</span>
  </button>
</template>
