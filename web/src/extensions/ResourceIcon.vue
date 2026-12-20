<script setup lang="ts">
import { computed, ref } from 'vue'
import { Package, UserRound } from 'lucide-vue-next'
import { api } from '@/api/client'

const props = withDefaults(defineProps<{ kind: 'avatar' | 'items'; id?: string; size?: 'sm' | 'md' | 'lg' | 'full' }>(), {
  size: 'md',
})
const url = computed(() => (props.id ? api.iconUrl(props.kind, props.id) : ''))
const failed = ref('')
</script>

<template>
  <span class="icon" :class="[kind, `size-${size}`]" aria-hidden="true">
    <img
      v-if="url && failed !== url"
      :key="url"
      :src="url"
      loading="lazy"
      decoding="async"
      alt=""
      @error="failed = url"
    />
    <component v-else :is="kind === 'items' ? Package : UserRound" :size="size === 'sm' ? 14 : size === 'lg' || size === 'full' ? 24 : 18" />
  </span>
</template>

<style scoped>
.icon {
  width: 2.5rem;
  aspect-ratio: 1;
  display: inline-grid;
  place-items: center;
  flex: none;
  overflow: hidden;
  border-radius: var(--radius-control);
  background: var(--bg-surface-subtle);
  color: var(--text-muted);
  box-shadow: inset 0 0 0 1px var(--border-subtle);
}
.icon.size-sm {
  width: 1.5rem;
  border-radius: 6px;
}
.icon.size-lg {
  width: 4rem;
  border-radius: 10px;
}
.icon.size-full {
  width: 100%;
  height: 100%;
  border-radius: 10px;
}
.icon img {
  width: 100%;
  height: 100%;
  object-fit: contain;
}
.items img { padding: 2px; }
.items.size-sm img { padding: 1px; }
.items.size-full img { padding: 3px; }
@media (max-width: 480px) {
  .icon.size-md { width: 2rem; }
  .icon.size-lg { width: 3.5rem; }
}
</style>
