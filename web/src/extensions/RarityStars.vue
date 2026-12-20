<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ rarity?: number }>()
const count = computed(() => {
  const n = props.rarity
  return n && Number.isFinite(n) ? Math.max(0, Math.min(6, Math.trunc(n))) : 0
})
</script>

<template>
  <span class="stars" :data-count="count" role="img" :aria-label="`${count} 星`">
    <svg v-for="n in count" :key="n" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
      <path d="m12 1 3.3 7 7.7 1-5.6 5.4 1.4 7.6L12 18.3 5.2 22l1.4-7.6L1 9l7.7-1Z" />
    </svg>
  </span>
</template>

<style scoped>
.stars {
  display: inline-flex;
  vertical-align: middle;
  color: #94a3b8;
  font-size: 0.75rem;
}
svg {
  width: 1em;
  height: 1em;
}
.stars[data-count="4"] { color: #64748b; }
.stars[data-count="5"] { color: #eab308; }
.stars[data-count="6"] {
  color: #f59e0b;
  filter: drop-shadow(0 0 2px #f59e0b66);
}
</style>
