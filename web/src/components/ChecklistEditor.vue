<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onDeactivated, onMounted, ref } from 'vue'
import { CheckSquare, RotateCcw, Settings2, Square, Trash2 } from 'lucide-vue-next'
import type { PostAction, StepDefinition, StepInstance } from '@/core/types'
import IosSelect from '@/components/IosSelect.vue'
import EzCheckbox from '@/components/EzCheckbox.vue'
import AddStepIcon from '@/components/icons/AddStepIcon.vue'

const POST_ACTION_OPTIONS = [
  { value: 'release', label: '自动释放（按启动策略空闲关机）' },
  { value: 'close_game', label: '关闭游戏并自动释放' },
  { value: 'keep_alive', label: '保持设备在线' },
]

const props = defineProps<{
  steps: StepInstance[]
  schemas: StepDefinition[]
  selectedStepId: string
  paramOpen?: boolean
  postAction: PostAction
  showPostAction?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:steps', steps: StepInstance[]): void
  (e: 'update:postAction', val: PostAction): void
  (e: 'select-step', stepId: string): void
  (e: 'reset-defaults'): void
}>()

const addMenuOpen = ref(false)
const addBtnEl = ref<HTMLElement | null>(null)
const addMenuEl = ref<HTMLElement | null>(null)
const addMenuPos = ref({ left: 0, top: 0, maxHeight: 340, opensUp: true })

// Scoped pointer drag-reorder & left-10% edge-trash removal for checklist steps
interface StepDragState {
  step: StepInstance
  fromIndex: number
  startX: number
  clientX: number
  clientY: number
  offsetX: number
  offsetY: number
  width: number
  height: number
  insertIndex: number
  inTrash: boolean
}

const stepListEl = ref<HTMLElement | null>(null)
const stepDrag = ref<StepDragState | null>(null)
const stepEdgeBounds = ref({ left: 0, top: 0, width: 80 })
let pendingStepDrag: {
  pointerId: number
  step: StepInstance
  fromIndex: number
  startX: number
  startY: number
  rect: DOMRect
} | null = null
let suppressStepClick = false

function computeStepEdgeBounds() {
  const ws =
    document.querySelector<HTMLElement>('.ez-tasks-workspace') ||
    document.querySelector<HTMLElement>('main')
  const rect = ws?.getBoundingClientRect()
  const stickyHeader = document.querySelector<HTMLElement>('.ez-tasks-workspace > .sticky')
  const left = rect ? Math.max(0, Math.round(rect.left)) : 0
  const top = stickyHeader ? Math.max(0, Math.round(stickyHeader.getBoundingClientRect().bottom)) : 0
  const containerW = rect ? rect.width : window.innerWidth
  const width = Math.max(64, Math.round(containerW * 0.1))
  stepEdgeBounds.value = { left, top, width }
  return stepEdgeBounds.value
}

function updateStepDragTarget(clientX: number, clientY: number) {
  const drag = stepDrag.value
  if (!drag) return
  drag.clientX = clientX
  drag.clientY = clientY

  const edge = computeStepEdgeBounds()
  const listEl = stepListEl.value
  const listRect = listEl?.getBoundingClientRect()
  const inLeftStrip = clientY >= edge.top && clientX <= edge.left + edge.width
  const pulledToEdge =
    !listRect || clientX < listRect.left + 16 || clientX <= drag.startX - 40
  const inTrash = inLeftStrip && pulledToEdge
  drag.inTrash = inTrash
  if (inTrash) {
    drag.insertIndex = -1
    return
  }

  if (!listEl || !listRect) {
    drag.insertIndex = -1
    return
  }
  const padX = 28
  const padY = 20
  if (
    clientX < listRect.left - padX ||
    clientX > listRect.right + padX ||
    clientY < listRect.top - padY ||
    clientY > listRect.bottom + padY
  ) {
    drag.insertIndex = -1
    return
  }

  const rows = Array.from(listEl.querySelectorAll<HTMLElement>('[data-step-row]'))
  let insertIdx = rows.length
  for (let i = 0; i < rows.length; i++) {
    const r = rows[i].getBoundingClientRect()
    if (clientY < r.top + r.height / 2) {
      insertIdx = i
      break
    }
  }
  drag.insertIndex = insertIdx
}

function detachStepDragListeners() {
  window.removeEventListener('pointermove', onStepPointerMove)
  window.removeEventListener('pointerup', onStepPointerUp)
  window.removeEventListener('pointercancel', onStepPointerCancel)
}

function onStepPointerDown(e: PointerEvent, st: StepInstance, idx: number) {
  if (e.button !== 0) return
  const target = e.target as HTMLElement | null
  if (target?.closest('[data-step-action]')) return
  const rowEl = e.currentTarget as HTMLElement | null
  if (!rowEl) return
  pendingStepDrag = {
    pointerId: e.pointerId,
    step: st,
    fromIndex: idx,
    startX: e.clientX,
    startY: e.clientY,
    rect: rowEl.getBoundingClientRect(),
  }
  window.addEventListener('pointermove', onStepPointerMove)
  window.addEventListener('pointerup', onStepPointerUp)
  window.addEventListener('pointercancel', onStepPointerCancel)
}

function onStepPointerMove(e: PointerEvent) {
  if (pendingStepDrag && e.pointerId === pendingStepDrag.pointerId) {
    const dx = e.clientX - pendingStepDrag.startX
    const dy = e.clientY - pendingStepDrag.startY
    if (Math.hypot(dx, dy) < 6) return
    const p = pendingStepDrag
    pendingStepDrag = null
    suppressStepClick = true
    computeStepEdgeBounds()
    stepDrag.value = {
      step: p.step,
      fromIndex: p.fromIndex,
      startX: p.startX,
      clientX: e.clientX,
      clientY: e.clientY,
      offsetX: p.startX - p.rect.left,
      offsetY: p.startY - p.rect.top,
      width: p.rect.width,
      height: p.rect.height,
      insertIndex: p.fromIndex,
      inTrash: false,
    }
    updateStepDragTarget(e.clientX, e.clientY)
    return
  }
  if (stepDrag.value) {
    e.preventDefault()
    updateStepDragTarget(e.clientX, e.clientY)
  }
}

function onStepPointerUp() {
  detachStepDragListeners()
  pendingStepDrag = null
  const drag = stepDrag.value
  stepDrag.value = null
  if (!drag) return

  if (drag.inTrash) {
    removeStep(drag.step.id)
  } else if (drag.insertIndex >= 0) {
    const fromIdx = props.steps.findIndex((s) => s.id === drag.step.id)
    if (fromIdx >= 0) {
      let toIdx = drag.insertIndex
      if (toIdx > fromIdx) toIdx -= 1
      if (toIdx !== fromIdx) {
        const next = [...props.steps]
        const [moved] = next.splice(fromIdx, 1)
        next.splice(toIdx, 0, moved)
        emit('update:steps', next)
      }
    }
  }
  setTimeout(() => {
    suppressStepClick = false
  }, 0)
}

function onStepPointerCancel() {
  detachStepDragListeners()
  pendingStepDrag = null
  stepDrag.value = null
  setTimeout(() => {
    suppressStepClick = false
  }, 0)
}

function positionAddMenu() {
  if (!addBtnEl.value) return
  const rect = addBtnEl.value.getBoundingClientRect()
  const pad = 8
  const gap = 6
  const estW = 240
  const stickyHeader = document.querySelector<HTMLElement>('.ez-tasks-workspace > .sticky')
  const safeTop = Math.max(pad, (stickyHeader?.getBoundingClientRect().bottom ?? 0) + pad)
  const spaceAbove = Math.max(0, rect.top - safeTop - gap)
  const spaceBelow = Math.max(0, window.innerHeight - rect.bottom - pad - gap)
  const measuredH = addMenuEl.value?.offsetHeight || Math.min(340, props.schemas.length * 36 + 12)
  const opensUp = spaceAbove >= measuredH || spaceAbove >= spaceBelow
  const maxHeight = Math.min(340, Math.max(120, opensUp ? spaceAbove : spaceBelow))
  const finalH = Math.min(measuredH, maxHeight)
  const left = Math.max(pad, Math.min(rect.left, window.innerWidth - estW - pad))
  const top = opensUp
    ? Math.max(safeTop, rect.top - gap - finalH)
    : Math.min(window.innerHeight - pad - finalH, rect.bottom + gap)
  addMenuPos.value = { left, top, maxHeight, opensUp }
}

async function toggleAddMenu() {
  if (addMenuOpen.value) {
    addMenuOpen.value = false
    return
  }
  positionAddMenu()
  addMenuOpen.value = true
  await nextTick()
  positionAddMenu()
}

function onDocPointerDown(e: PointerEvent) {
  if (!addMenuOpen.value) return
  const target = e.target as Node
  if (addBtnEl.value?.contains(target) || addMenuEl.value?.contains(target)) return
  addMenuOpen.value = false
}

function onDocKeyDown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    if (addMenuOpen.value) addMenuOpen.value = false
    if (stepDrag.value || pendingStepDrag) onStepPointerCancel()
  }
}

function onViewportChange() {
  if (addMenuOpen.value) positionAddMenu()
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocPointerDown)
  document.addEventListener('keydown', onDocKeyDown)
  window.addEventListener('resize', onViewportChange)
  window.addEventListener('scroll', onViewportChange, true)
})

onDeactivated(() => {
  addMenuOpen.value = false
  if (stepDrag.value || pendingStepDrag) onStepPointerCancel()
})
onBeforeUnmount(() => {
  detachStepDragListeners()
  document.removeEventListener('pointerdown', onDocPointerDown)
  document.removeEventListener('keydown', onDocKeyDown)
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange, true)
})

const schemaMap = computed(() => {
  const m = new Map<string, StepDefinition>()
  for (const s of props.schemas) m.set(s.id, s)
  return m
})

const ROGUELIKE_THEME_LABEL: Record<string, string> = {
  Phantom: '傀影',
  Mizuki: '水月',
  Sami: '萨米',
  Sarkaz: '萨卡兹',
  JieGarden: '界园',
}

function summarizeStep(st: StepInstance): string {
  const p = st.params ?? {}
  switch (st.definitionId) {
    case 'StartUp': {
      const base = `${String(p.client_type ?? 'Bilibili')} · ${p.start_game_enabled === false ? '仅登录' : '启动客户端'}`
      return p.account_name ? `${base} · ${String(p.account_name)}` : base
    }
    case 'CloseDown':
      return p.client_type ? `关闭 ${String(p.client_type)}` : '关闭当前客户端'
    case 'Recruit':
      return `最多 ${String(p.times ?? 4)} 次 · ${p.expedite ? '加急' : '不加急'}`
    case 'Infrast': {
      const mode = Number(p.mode ?? 0)
      if (mode === 10000) {
        return `自定义排班 · ${p.filename ? String(p.filename) : '未指定JSON'} #${Number(p.plan_index ?? 0)}`
      }
      if (mode === 20000) {
        return `一键轮换 · 无人机 ${String(p.drones ?? 'Money')}`
      }
      return `无人机 ${String(p.drones ?? 'Money')} · 心情 ${Math.round(Number(p.threshold ?? 0.3) * 100)}%`
    }
    case 'Fight': {
      const stage = p.stage ? String(p.stage) : '当前/上次'
      const med = Number(p.medicine ?? 0)
      const times = Number(p.times ?? 0)
      return `${stage} · 药 ${med} · ${times > 0 ? `${times}次` : '不限次'}`
    }
    case 'RemainingSanity':
      return `${p.stage ? String(p.stage) : '当前/上次'} · 不吃药不碎石`
    case 'Mall':
      return p.shopping ? '访问好友并自动购物' : '仅访问好友'
    case 'Roguelike': {
      const theme = ROGUELIKE_THEME_LABEL[String(p.theme ?? 'Phantom')] ?? String(p.theme ?? 'Phantom')
      const mode = Number(p.mode ?? 0)
      return `${theme} · 模式${mode} · ${String(p.core_char || '默认干员')}`
    }
    case 'Reclamation':
      return `${p.theme === 'Fire' ? '沙中之火' : '沙洲遗闻'} · ${Number(p.mode ?? 0) === 1 ? '自动制造' : '刷分'}`
    case 'Copilot':
      return `${p.filename ? String(p.filename) : '未填作业路径'} · ${Number(p.loop_times ?? 1)}次`
    case 'SSSCopilot':
      return `${p.filename ? String(p.filename) : '未填保全作业'} · ${Number(p.loop_times ?? 1)}次`
    case 'ParadoxCopilot': {
      const list = Array.isArray(p.list) ? p.list : []
      return p.filename ? String(p.filename) : list.length ? `${list.length} 个悖论作业` : '未填作业'
    }
    case 'Depot':
      return '自动识别仓库材料'
    case 'OperBox':
      return '自动识别干员与练度'
    case 'Custom': {
      const names = Array.isArray(p.task_names) ? p.task_names : []
      return names.length ? names.join(' / ') : '未配置子任务'
    }
    case 'VideoRecognition':
      return p.filename ? String(p.filename) : '未填视频路径'
    default:
      return ''
  }
}

function toggleStep(stepId: string) {
  if (suppressStepClick) return
  const next = props.steps.map((s) => (s.id === stepId ? { ...s, enabled: !s.enabled } : s))
  emit('update:steps', next)
}

function toggleAll(enabled: boolean) {
  emit(
    'update:steps',
    props.steps.map((s) => ({ ...s, enabled })),
  )
}

function addStep(def: StepDefinition) {
  const defaults: Record<string, unknown> = {}
  for (const f of def.fields) {
    defaults[f.key] = f.default === undefined ? null : JSON.parse(JSON.stringify(f.default))
  }
  const id = `step-${def.id.toLowerCase()}-${Math.random().toString(36).slice(2, 6)}`
  const next: StepInstance[] = [
    ...props.steps,
    {
      id,
      definitionId: def.id,
      definitionVersion: def.version,
      label: def.label,
      enabled: true,
      params: defaults,
    },
  ]
  emit('update:steps', next)
  emit('select-step', id)
  addMenuOpen.value = false
}

function removeStep(stepId: string) {
  emit(
    'update:steps',
    props.steps.filter((s) => s.id !== stepId),
  )
}
</script>

<template>
  <div class="flex flex-1 flex-col">
    <!-- Step Checklist with iOS SVG Left->Right / Right->Left Checkmark + 1px Strikethrough + Scoped Drag Reorder -->
    <div ref="stepListEl" class="relative flex-1 space-y-1.5">
      <template v-for="(st, idx) in steps" :key="st.id">
        <div
          v-if="stepDrag && !stepDrag.inTrash && stepDrag.insertIndex === idx"
          class="pointer-events-none h-0.5 rounded-full bg-[var(--accent)] shadow-[0_0_6px_var(--accent)]"
        />
        <div
          data-step-row
          class="group flex select-none items-center justify-between gap-2 rounded-[var(--radius-control)] border px-2.5 py-2 transition-colors duration-200"
          :class="[
            stepDrag?.step.id === st.id
              ? 'border-dashed border-[var(--accent)]/60 bg-[var(--accent-soft)]/40 opacity-35'
              : selectedStepId === st.id && (paramOpen ?? true)
                ? 'border-[var(--accent)] bg-[var(--accent-soft)]'
                : 'border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] hover:bg-[var(--bg-surface-hover)]',
            stepDrag ? 'cursor-grabbing' : 'cursor-grab',
          ]"
          @pointerdown="onStepPointerDown($event, st, idx)"
        >
          <button
            type="button"
            class="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5 text-left"
            @click="toggleStep(st.id)"
          >
            <!-- Default animated SVG Checkbox (Check draws L->R, Uncheck erases R->L) -->
            <EzCheckbox :model-value="st.enabled" decorative />

            <div class="min-w-0 flex-1">
              <div class="truncate text-xs font-semibold text-[var(--text-primary)]">
                <span class="ez-strike-label" :class="{ 'is-struck': !st.enabled }">
                  {{ st.label || schemaMap.get(st.definitionId)?.label || st.definitionId }}
                </span>
              </div>
              <div v-if="summarizeStep(st)" class="truncate text-[10.5px] text-[var(--text-muted)]">
                {{ summarizeStep(st) }}
              </div>
            </div>
          </button>

          <div class="flex shrink-0 items-center gap-0.5">
            <button
              type="button"
              data-step-action
              title="展开/收起参数配置"
              class="ez-press flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-[var(--text-secondary)] hover:bg-[var(--bg-surface)] hover:text-[var(--accent)]"
              @click="emit('select-step', st.id)"
            >
              <Settings2
                class="ez-gear h-4 w-4"
                :class="{ 'is-open': selectedStepId === st.id && (paramOpen ?? true) }"
              />
            </button>
            <button
              type="button"
              data-step-action
              title="移除步骤"
              class="ez-press flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-[var(--text-muted)] opacity-60 transition hover:bg-[var(--bg-surface)] hover:text-[var(--danger)] hover:opacity-100"
              @click="removeStep(st.id)"
            >
              <Trash2 class="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </template>
      <div
        v-if="stepDrag && !stepDrag.inTrash && stepDrag.insertIndex === steps.length"
        class="pointer-events-none h-0.5 rounded-full bg-[var(--accent)] shadow-[0_0_6px_var(--accent)]"
      />
    </div>

    <!-- Teleported Left 10% Trash Overlay & Floating Step Ghost (scoped strictly to ChecklistEditor drag) -->
    <Teleport to="body">
      <div
        v-if="stepDrag"
        aria-hidden="true"
        class="pointer-events-none fixed bottom-0 z-[9500] flex flex-col items-center justify-around overflow-hidden backdrop-blur-[2px] transition-colors duration-200"
        :class="stepDrag.inTrash ? 'bg-red-500/25 text-red-500' : 'bg-slate-500/15 text-slate-400'"
        :style="{
          left: `${stepEdgeBounds.left}px`,
          top: `${stepEdgeBounds.top}px`,
          width: `${stepEdgeBounds.width}px`,
          maskImage: 'linear-gradient(to right, black, #000c 45%, transparent)',
        }"
      >
        <Trash2
          v-for="n in 12"
          :key="n"
          class="h-6 w-6 opacity-80"
        />
      </div>

      <div
        v-if="stepDrag"
        class="pointer-events-none fixed z-[9600] flex items-center justify-between gap-2 rounded-[var(--radius-control)] border px-2.5 py-2 shadow-xl backdrop-blur-md transition-colors"
        :class="
          stepDrag.inTrash
            ? 'border-[var(--danger)] bg-[var(--danger-soft)] text-[var(--danger)]'
            : 'border-[var(--accent)] bg-[var(--bg-surface)]/95 text-[var(--text-primary)]'
        "
        :style="{
          left: `${stepDrag.clientX - stepDrag.offsetX}px`,
          top: `${stepDrag.clientY - stepDrag.offsetY}px`,
          width: `${stepDrag.width}px`,
          minHeight: `${stepDrag.height}px`,
        }"
      >
        <div class="min-w-0 flex-1">
          <div class="truncate text-xs font-semibold">
            {{ stepDrag.step.label || schemaMap.get(stepDrag.step.definitionId)?.label || stepDrag.step.definitionId }}
          </div>
          <div v-if="summarizeStep(stepDrag.step)" class="truncate text-[10.5px] opacity-75">
            {{ summarizeStep(stepDrag.step) }}
          </div>
        </div>
        <span
          v-if="stepDrag.inTrash"
          class="shrink-0 rounded-full bg-[var(--danger)] px-2 py-0.5 text-[10px] font-semibold text-white"
        >
          松手移除
        </span>
      </div>
    </Teleport>

    <!-- Bottom Row 1: ＋ (placeholder icon) · 全选 · 清空 · 默认设置 -->
    <div class="relative mt-3 grid grid-cols-4 gap-1.5">
      <button
        ref="addBtnEl"
        type="button"
        :title="addMenuOpen ? '收起添加菜单' : '添加功能步骤'"
        class="ez-press inline-flex cursor-pointer items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] py-1.5 text-sm font-bold text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
        :class="{ 'border-[var(--accent)] ring-2 ring-[var(--accent-soft)]': addMenuOpen }"
        @click="toggleAddMenu"
      >
        <AddStepIcon :open="addMenuOpen" />
      </button>
      <button
        type="button"
        class="ez-press inline-flex cursor-pointer items-center justify-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] py-1.5 text-[11px] font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
        @click="toggleAll(true)"
      >
        <CheckSquare class="h-3 w-3" />
        全选
      </button>
      <button
        type="button"
        class="ez-press inline-flex cursor-pointer items-center justify-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] py-1.5 text-[11px] font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
        @click="toggleAll(false)"
      >
        <Square class="h-3 w-3" />
        清空
      </button>
      <button
        type="button"
        class="ez-press inline-flex cursor-pointer items-center justify-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] py-1.5 text-[11px] font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
        @click="emit('reset-defaults')"
      >
        <RotateCcw class="h-3 w-3" />
        默认设置
      </button>

      <!-- Adaptive Add Step Popover (opens upward when space suffices, downward otherwise) -->
      <Teleport to="body">
        <Transition name="ios-pop">
          <div
            v-if="addMenuOpen"
            ref="addMenuEl"
            class="ez-card fixed z-[9990] w-60 overflow-y-auto p-1.5"
            :style="{
              left: `${addMenuPos.left}px`,
              top: `${addMenuPos.top}px`,
              maxHeight: `${addMenuPos.maxHeight}px`,
              transformOrigin: addMenuPos.opensUp ? 'bottom left' : 'top left',
              boxShadow: 'var(--shadow-popover)',
            }"
            @pointerdown.stop
          >
            <button
              v-for="def in schemas"
              :key="def.id"
              type="button"
              class="flex w-full cursor-pointer items-center justify-between rounded-lg px-2.5 py-2 text-left text-xs hover:bg-[var(--bg-surface-hover)]"
              @click="addStep(def)"
            >
              <span class="font-medium text-[var(--text-primary)]">{{ def.label }}</span>
              <span class="font-mono text-[10px] text-[var(--text-muted)]">{{ def.id }}</span>
            </button>
          </div>
        </Transition>
      </Teleport>
    </div>

    <!-- Optional Post-Action -->
    <div v-if="showPostAction" class="mt-2.5 flex items-center justify-between gap-2 border-t border-[var(--border-subtle)] pt-2.5">
      <span class="shrink-0 text-[11px] text-[var(--text-secondary)]">完成后动作</span>
      <IosSelect
        :model-value="postAction"
        :options="POST_ACTION_OPTIONS"
        compact
        @update:model-value="emit('update:postAction', $event as PostAction)"
      />
    </div>

    <!-- Bottom Row 2: Injected Action Bar (Overview: Link Start! + Gray 保存任务; Tasks: iOS 时间设置 + Gray 保存任务) -->
    <div class="mt-2.5 pt-1">
      <slot name="footer-actions" />
    </div>
  </div>
</template>
