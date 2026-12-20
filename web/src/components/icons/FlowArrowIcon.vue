<template>
  <svg
    viewBox="0 0 24 14"
    class="h-3.5 w-6 shrink-0 text-[var(--text-muted)]"
    aria-hidden="true"
  >
    <!-- Base subtle iOS stem + chevron -->
    <path
      d="M2.5 7H19.5M15.5 3.2L19.8 7L15.5 10.8"
      fill="none"
      stroke="currentColor"
      stroke-width="1.65"
      stroke-linecap="round"
      stroke-linejoin="round"
      stroke-opacity="0.4"
    />
    <!-- Phase 1: Beam travels left -> right along shaft to tip (19.8, 7) -->
    <path
      class="flow-shaft"
      d="M2.5 7L19.8 7"
      fill="none"
      stroke="var(--accent)"
      stroke-width="1.75"
      stroke-linecap="round"
    />
    <!-- Phase 2: Upon hitting tip (19.8, 7), splits & reflects simultaneously to upper-left & lower-left -->
    <path
      class="flow-wing"
      d="M19.8 7L15.5 3.2"
      fill="none"
      stroke="var(--accent)"
      stroke-width="1.75"
      stroke-linecap="round"
    />
    <path
      class="flow-wing"
      d="M19.8 7L15.5 10.8"
      fill="none"
      stroke="var(--accent)"
      stroke-width="1.75"
      stroke-linecap="round"
    />
  </svg>
</template>

<style scoped>
/* Shaft length = 17.3 */
@keyframes flowShaft {
  0% {
    stroke-dasharray: 7 24;
    stroke-dashoffset: 7;
    opacity: 0;
  }
  10% {
    opacity: 0.95;
  }
  58% {
    stroke-dasharray: 7 24;
    stroke-dashoffset: -17.5;
    opacity: 0.95;
  }
  68%,
  100% {
    stroke-dasharray: 7 24;
    stroke-dashoffset: -22;
    opacity: 0;
  }
}

/* Wing length = ~5.74, starts right as shaft reaches tip (~46%) and reflects outward */
@keyframes flowWing {
  0%,
  44% {
    stroke-dasharray: 4.2 12;
    stroke-dashoffset: 4.2;
    opacity: 0;
  }
  52% {
    opacity: 0.95;
  }
  84% {
    stroke-dasharray: 4.2 12;
    stroke-dashoffset: -6.2;
    opacity: 0.85;
  }
  94%,
  100% {
    stroke-dasharray: 4.2 12;
    stroke-dashoffset: -8;
    opacity: 0;
  }
}

.flow-shaft {
  animation: flowShaft 2.1s cubic-bezier(0.35, 0, 0.25, 1) infinite;
}

.flow-wing {
  animation: flowWing 2.1s cubic-bezier(0.2, 0.7, 0.3, 1) infinite;
}

@media (prefers-reduced-motion: reduce) {
  .flow-shaft,
  .flow-wing {
    animation: none;
    opacity: 0;
  }
}
</style>
