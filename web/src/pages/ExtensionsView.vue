<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { appState } from '@/core/state'
import { coalesceRefresh } from '@/core/refresh'
import { BookOpen, Building2, Boxes, Tags, Gamepad2, Check } from 'lucide-vue-next'
import { api } from '@/api/client'
import IosSelect from '@/components/IosSelect.vue'
import type { Catalog } from '@/extensions/model'
import FileTool from '@/extensions/FileTool.vue'
import RecognitionTool from '@/extensions/RecognitionTool.vue'
import TaskActions from '@/extensions/TaskActions.vue'
const tools = [
  { id: 'copilot', title: '作业站', icon: BookOpen },
  { id: 'infrast', title: '基建排班', icon: Building2 },
  { id: 'inventory', title: '仓库与干员', icon: Boxes },
  { id: 'recruit', title: '公招助手', icon: Tags },
  { id: 'games', title: '活动小游戏', icon: Gamepad2 },
]
const active = ref('copilot'),
  game = ref(''),
  catalog = ref<Catalog>(),
  error = ref('')
const gameOptions = computed(() =>
  Object.entries(catalog.value?.games ?? {}).map(([id, doc]) => ({
    value: id,
    label: `${doc || id} · ${id.split('@').slice(1, -1).join(' / ')}`,
  })),
)
const load = coalesceRefresh(async () => {
  error.value = ''
  try {
    catalog.value = await api.extensionCatalog()
  } catch (e) {
    error.value = String(e)
  }
})
watch(() => appState.navigationRefreshTick, load, { immediate: true })
watch(active, (tool) => {
  if (tool === 'inventory' || tool === 'recruit') void load()
})
</script>
<template>
  <div class="extensions min-w-0 space-y-4 p-4 lg:p-6">
    <header class="row">
      <h1 class="mr-auto text-lg font-bold">扩展</h1>
      <span v-if="catalog" class="hint">{{
        catalog.sim ? '模拟模式 · 不操作游戏，不生成识别数据' : '实际模式 · 运行前请确认游戏界面'
      }}</span>
    </header>
    <nav aria-label="选择扩展" class="ez-card tools p-2">
      <button
        v-for="t in tools"
        :key="t.id"
        class="ez-press"
        :aria-pressed="active === t.id"
        @click="active = t.id"
      >
        <component :is="t.icon" :size="21" />{{ t.title
        }}<Check v-if="active === t.id" class="absolute top-2 right-2" :size="14" />
      </button>
    </nav>
    <div v-if="error" class="row">{{ error }}<button @click="load">重试</button></div>
    <section v-if="catalog" class="ez-card min-w-0 p-4 lg:p-5">
      <KeepAlive>
        <FileTool
          v-if="active === 'copilot' || active === 'infrast'"
          :key="active"
          :scope="active"
          :sim="catalog.sim"
        />
        <RecognitionTool
          v-else-if="active === 'inventory' || active === 'recruit'"
          :key="active"
          :recruit="active === 'recruit'"
          :catalog="catalog"
        />
        <div v-else class="space-y-4">
          <h2>活动小游戏</h2>
          <p class="hint">
            来自本地 MaaCore
            资源。入口存在不代表活动开放，部分玩法需要额外配置。请先进入对应活动界面，确认可能消耗的道具。
          </p>
          <IosSelect
            v-if="gameOptions.length"
            :model-value="game"
            :options="gameOptions"
            full-width
            placeholder="选择活动入口"
            aria-label="小游戏入口"
            @update:model-value="(v) => (game = String(v))"
          />
          <p v-else>当前资源未发现 MiniGame 入口，请检查资源版本。</p>
          <template v-if="game"
            ><p>{{ catalog.games[game] }}</p>
            <code>{{ game }}</code>
            <TaskActions
              :key="game"
              :sim="catalog.sim"
              kind="Custom"
              :title="'活动 · ' + game.split('@').slice(1, -1).join(' / ')"
              :params="{ task_names: [game] }"
          /></template>
        </div>
      </KeepAlive>
    </section>
    <p v-else-if="!error">正在读取 MAA 资源…</p>
  </div>
</template>
<style>
.extensions {
  font-size: 14px;
  color: var(--text-primary);
  overflow-wrap: anywhere;
}
.extensions .tools {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(130px, 100%), 1fr));
  gap: 8px;
}
.extensions .tools button {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-direction: column;
  height: 84px;
  gap: 7px;
  font-weight: 600;
}
.extensions .row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
}
.extensions .hint {
  font-size: 12px;
  color: var(--text-secondary);
  line-height: 1.7;
}
.extensions h2 {
  font-size: 16px;
  font-weight: 700;
}
.extensions :is(input, textarea, select, button):not(.ez-ios-select) {
  min-width: 0;
  max-width: 100%;
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-control);
  padding: 8px 12px;
  background: var(--bg-surface);
  color: inherit;
  font-size: 13px;
}
.extensions button {
  cursor: pointer;
  transition: background var(--dur-state);
}
.extensions button:hover:not(:disabled) {
  background: var(--bg-surface-hover);
}
.extensions button[aria-pressed='true'] {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent);
}
.extensions button.primary {
  background: var(--accent);
  border-color: transparent;
  color: var(--accent-fg);
  font-weight: 600;
}
.extensions button.primary:hover:not(:disabled) {
  background: var(--accent-hover);
}
.extensions button:disabled {
  opacity: 0.5;
  cursor: default;
}
.extensions a {
  color: var(--accent);
}
.extensions .error {
  color: var(--danger);
}
.extensions th,
.extensions td {
  text-align: left;
  border-bottom: 1px solid var(--border-subtle);
  padding: 10px 6px;
  font-size: 13px;
}
.extensions pre {
  max-height: 20rem;
  overflow: auto;
  font-size: 12px;
  white-space: pre-wrap;
}
</style>
