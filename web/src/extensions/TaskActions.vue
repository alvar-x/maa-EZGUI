<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api } from '@/api/client'
import { appState, refreshTasksAndPlans } from '@/core/state'
import { buildExtensionVisualPayload, findSavedTask } from './model'
const props = defineProps<{
  kind: string
  title: string
  params: Record<string, unknown>
  sim: boolean
  file?: { scope: string; data: unknown }
  disabled?: boolean
}>()
const emit = defineEmits<{ run: [id: string] }>()
const busy = ref(false),
  message = ref(''),
  error = ref(''),
  toml = ref('')
const savedTask = computed(() => findSavedTask(appState.tasks, props.title))
const runBtnEl = ref<HTMLButtonElement | null>(null)
const confirmPopoverEl = ref<HTMLElement | null>(null)
const runConfirmOpen = ref(false)
const confirmPos = ref({ left: 0, top: 0, opensUp: true })
const runConfirmText = computed(
  () => (props.sim ? '模拟运行' : '将入队并操作游戏') + '「' + props.title + '」，确认继续？',
)

function positionConfirmPopover() {
  const anchor = runBtnEl.value
  if (!anchor) return
  const rect = anchor.getBoundingClientRect()
  const pad = 8
  const popW = confirmPopoverEl.value?.offsetWidth || 256
  const popH = confirmPopoverEl.value?.offsetHeight || 104
  const left = Math.max(pad, Math.min(window.innerWidth - popW - pad, rect.left + rect.width / 2 - popW / 2))
  const opensUp = rect.top >= popH + pad + 6 || window.innerHeight - rect.bottom < popH + pad + 6
  const top = opensUp
    ? Math.max(pad, rect.top - popH - 8)
    : Math.min(window.innerHeight - popH - pad, rect.bottom + 8)
  confirmPos.value = { left, top, opensUp }
}

async function toggleRunConfirm() {
  if (busy.value || props.disabled) return
  if (runConfirmOpen.value) {
    runConfirmOpen.value = false
    return
  }
  positionConfirmPopover()
  runConfirmOpen.value = true
  await nextTick()
  positionConfirmPopover()
}

function closeRunConfirm() {
  runConfirmOpen.value = false
}

function onDocPointerDown(e: PointerEvent) {
  if (!runConfirmOpen.value) return
  const target = e.target as Node | null
  if (confirmPopoverEl.value?.contains(target) || runBtnEl.value?.contains(target)) return
  runConfirmOpen.value = false
}

function onDocKeyDown(e: KeyboardEvent) {
  if (runConfirmOpen.value && e.key === 'Escape') runConfirmOpen.value = false
}

function onViewportChange() {
  if (runConfirmOpen.value) positionConfirmPopover()
}

onMounted(async () => {
  document.addEventListener('pointerdown', onDocPointerDown, true)
  document.addEventListener('keydown', onDocKeyDown)
  window.addEventListener('resize', onViewportChange)
  window.addEventListener('scroll', onViewportChange, true)
  if (appState.tasks.length) return
  busy.value = true
  try {
    await refreshTasksAndPlans()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointerDown, true)
  document.removeEventListener('keydown', onDocKeyDown)
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange, true)
})

watch(
  () => [props.title, props.params, props.file?.data],
  () => {
    runConfirmOpen.value = false
    message.value = error.value = toml.value = ''
  },
  { deep: true },
)
let previous = '',
  path = ''
async function submit(action: 'dry' | 'save' | 'run') {
  if (busy.value || props.disabled) return
  runConfirmOpen.value = false
  busy.value = true
  message.value = error.value = toml.value = ''
  try {
    if (action === 'save' && savedTask.value) {
      await api.deleteTask(savedTask.value.id, false)
      await refreshTasksAndPlans()
      message.value = '已从单次任务库移除'
      return
    }
    const def = appState.schemas.find((s) => s.id === props.kind)
    if (!def) throw Error('找不到任务定义，请刷新页面')
    const params = { ...props.params }
    const name = props.title
    if (props.file) {
      const { scope, data } = props.file
      const content = JSON.stringify(data, null, 2)
      if (previous !== content) {
        const file = new File([content], scope + '-' + Date.now() + '.json', { type: 'application/json' })
        path = (await api.uploadMAAFile(scope, '', file)).usagePath
        previous = content
      }
      params.filename = path
    }
    const visual = buildExtensionVisualPayload(def, params, {
      autoStart: true,
      schemas: appState.schemas,
      tasks: appState.tasks,
    })
    const draft = { name, mode: 'visual' as const, visual, defaultLocalTime: '00:00' }
    if (action === 'dry') {
      toml.value = (await api.dryRunDraft(draft)).toml
      message.value = props.sim ? '模拟解析通过' : 'maa-cli 试编译通过'
    } else if (action === 'save') {
      await api.createTask(draft)
      message.value = '已加入单次任务库，可在「任务与排程」中编辑'
      await refreshTasksAndPlans()
    } else {
      const run = await api.runEphemeral(name, visual)
      message.value = '已入队 · ' + run.id
      emit('run', run.id)
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <div class="space-y-2 border-t border-[var(--border-subtle)] pt-4">
    <p v-if="file" class="hint">以下操作会将当前 JSON 存入设置中的 MAA 文件管理。</p>
    <div class="row">
      <button :disabled="busy || disabled" @click="submit('dry')">试编译</button
      ><button :disabled="busy || disabled" @click="submit('save')">
        {{ savedTask ? '取消保存为单次任务' : '保存为单次任务' }}
      </button
      ><button
        ref="runBtnEl"
        class="primary"
        :disabled="busy || disabled"
        :aria-expanded="runConfirmOpen"
        @click="toggleRunConfirm"
      >
        {{ sim ? '模拟运行' : '运行一次' }}
      </button>
    </div>
    <p role="status" :class="error ? 'error' : 'hint'">{{ busy ? '处理中…' : error || message }}</p>
    <pre v-if="toml" class="ez-card-subtle p-3">{{ toml }}</pre>
    <Teleport to="body">
      <Transition name="ios-pop">
        <div
          v-if="runConfirmOpen"
          ref="confirmPopoverEl"
          role="dialog"
          aria-modal="false"
          aria-label="确认运行扩展任务"
          class="ez-card fixed z-[9992] w-64 max-w-[calc(100vw-16px)] space-y-2.5 p-3"
          :style="{
            left: `${confirmPos.left}px`,
            top: `${confirmPos.top}px`,
            transformOrigin: confirmPos.opensUp ? 'bottom center' : 'top center',
            boxShadow: 'var(--shadow-popover)',
          }"
          @pointerdown.stop
        >
          <p class="text-xs leading-relaxed font-semibold break-all text-[var(--text-primary)]">
            {{ runConfirmText }}
          </p>
          <div class="grid grid-cols-2 gap-2">
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg bg-[var(--accent)] py-1.5 text-xs font-bold text-white shadow-xs hover:opacity-95"
              @click="submit('run')"
            >
              确定
            </button>
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-hover)] py-1.5 text-xs font-semibold text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
              @click="closeRunConfirm"
            >
              取消
            </button>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>
