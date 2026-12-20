<template>
  <svg
    viewBox="0 0 20 20"
    class="h-4 w-4 shrink-0 overflow-visible"
    aria-hidden="true"
  >
    <circle
      cx="10"
      cy="10"
      r="8"
      class="transition-all duration-200"
      :fill="open ? 'var(--accent-soft)' : 'transparent'"
      :stroke="open ? 'var(--accent)' : 'currentColor'"
      stroke-width="1.5"
      :stroke-opacity="open ? 0.9 : 0.45"
    />
    <g
      class="add-step-cross"
      :class="{ 'is-open': open }"
    >
      <path
        d="M10 6.5V13.5M6.5 10H13.5"
        fill="none"
        :stroke="open ? 'var(--accent)' : 'currentColor'"
        stroke-width="1.75"
        stroke-linecap="round"
      />
    </g>
  </svg>
</template>

<script setup lang="ts">
defineProps<{
  open?: boolean
}>()
</script>

<style scoped>
.add-step-cross {
  transform-origin: 10px 10px;
  transition: transform var(--dur-spring, 380ms) var(--ease-ios-spring, cubic-bezier(0.2, 0.9, 0.25, 1.06));
}

.add-step-cross.is-open {
  transform: rotate(45deg);
}

@media (prefers-reduced-motion: reduce) {
  .add-step-cross {
    transition: none;
  }
}
</style>
