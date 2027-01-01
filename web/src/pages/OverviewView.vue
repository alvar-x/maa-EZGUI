<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Clock, Gamepad2, Monitor, Smartphone, Sparkles, Terminal, X } from 'lucide-vue-next'
import { api, ApiError } from '@/api/client'
import { overviewPostAction } from '@/core/overview'
import {
  appState,
  buildCanonical8Steps,
  clientId,
  refreshOverview,
  refreshPRTSEvents,
  refreshTasksAndPlans,
  showToast,
  startLeaseHeartbeat,
} from '@/core/state'
import type { PostAction, StepDefinition, StepInstance, VisualTaskPayload } from '@/core/types'
import SchemaForm from '@/ui/SchemaForm.vue'
import OnboardingWizard from '@/components/OnboardingWizard.vue'
import ChecklistEditor from '@/components/ChecklistEditor.vue'
import IosSelect from '@/components/IosSelect.vue'

const router = useRouter()
const quickRun = ref<HTMLElement | null>(null)

function focusQuickRun() {
  quickRun.value?.focus({ preventScroll: true })
  quickRun.value?.scrollIntoView({ block: 'start', behavior: 'smooth' })
}

const NEW_TASK_VALUE = '__new__'
const OVERVIEW_MAX_LIVE_LINES = 80
const liveLogBoxRef = ref<HTMLElement | null>(null)
const overviewLiveLogs = computed(() => appState.liveLogs.slice(-OVERVIEW_MAX_LIVE_LINES))

watch(
  () => [appState.liveLogs.length, appState.liveLogs[appState.liveLogs.length - 1] ?? ''] as const,
  async () => {
    const el = liveLogBoxRef.value
    const stickToBottom = !el || el.scrollHeight - el.scrollTop - el.clientHeight < 48
    await nextTick()
    if (liveLogBoxRef.value && stickToBottom) {
      liveLogBoxRef.value.scrollTop = liveLogBoxRef.value.scrollHeight
    }
  },
)

// Overview "一键长草" state: defaults to "新任务" (canonical 8 MAA PC steps), or selects stored task
const selectedTaskKey = ref<string>(NEW_TASK_VALUE)
const draftSteps = ref<StepInstance[]>([])
const draftPostAction = ref<PostAction>(overviewPostAction())
const selectedStepId = ref<string>('')
const mobileDrawerOpen = ref(false)
const busyAction = ref<string>('')

// Centered iOS Save Modal & Exclusive Confirmation Modal & Run Log Modal
const saveModal = ref<
  | { mode: 'new'; name: string; error: string }
  | { mode: 'overwrite'; taskId: string; taskName: string }
  | null
>(null)
const exclusiveConfirmOpen = ref(false)
const logModal = ref<{ runName: string; stdout: string; stderr: string } | null>(null)

const visualTasks = computed(() => appState.tasks.filter((t) => t.mode === 'visual' && !t.archived))
const taskSelectOptions = computed(() => [
  { value: NEW_TASK_VALUE, label: '新任务' },
  ...visualTasks.value.map((t) => ({ value: t.id, label: t.name })),
])
const schemaMap = computed(() => {
  const m = new Map<string, StepDefinition>()
  for (const s of appState.schemas) m.set(s.id, s)
  return m
})

const selectedStep = computed(() => draftSteps.value.find((s) => s.id === selectedStepId.value) ?? null)
const selectedDef = computed(() =>
  selectedStep.value ? schemaMap.value.get(selectedStep.value.definitionId) ?? null : null,
)
const enabledStepCount = computed(() => draftSteps.value.filter((s) => s.enabled).length)

function resetToDefaultNewTask() {
  selectedTaskKey.value = NEW_TASK_VALUE
  draftSteps.value = buildCanonical8Steps(appState.schemas)
  draftPostAction.value = overviewPostAction()
  selectedStepId.value = draftSteps.value[0]?.id ?? ''
}

function handleTaskDropdownChange(val: string) {
  if (val === NEW_TASK_VALUE) {
    resetToDefaultNewTask()
    return
  }
  const t = visualTasks.value.find((x) => x.id === val)
  if (!t?.visual) return
  selectedTaskKey.value = t.id
  draftSteps.value = JSON.parse(JSON.stringify(t.visual.steps)) as StepInstance[]
  draftPostAction.value = overviewPostAction(t.visual.postAction)
  selectedStepId.value = draftSteps.value[0]?.id ?? ''
}

watch(
  () => appState.schemas,
  (list) => {
    if (draftSteps.value.length === 0 && list.length > 0) {
      resetToDefaultNewTask()
    }
  },
  { immediate: true },
)

const statusSummaryKey = computed(() => {
  if (appState.overview?.liveProgress) {
    const lp = appState.overview.liveProgress
    return `run-${lp.ordinal}-${lp.displayName}`
  }
  return `dev-${appState.overview?.device.deviceState ?? 'off'}`
})

const nowMs = ref(Date.now())
const serverOffsetMs = ref(0)
let tickTimer: ReturnType<typeof setInterval> | null = null

watch(
  () => appState.overview?.serverTime,
  (st) => {
    if (st) serverOffsetMs.value = st - Date.now()
  },
  { immediate: true },
)

onMounted(() => {
  tickTimer = setInterval(() => {
    nowMs.value = Date.now()
  }, 1000)
  if (!appState.prtsFeed || appState.prtsFeed.stale || (appState.overview?.dailyTips ?? []).length === 0) {
    void refreshPRTSEvents(false).then((res) => {
      if (res.ok) void refreshOverview()
    })
  }
})

onBeforeUnmount(() => {
  if (tickTimer) {
    clearInterval(tickTimer)
    tickTimer = null
  }
})

const liveGraceSec = computed(() => {
  const ov = appState.overview
  if (!ov || ov.device.deviceState !== 'ready' || ov.liveProgress) return 0
  if (ov.device.graceUntil) {
    return Math.max(0, Math.ceil((ov.device.graceUntil - (nowMs.value + serverOffsetMs.value)) / 1000))
  }
  return ov.graceRemainingSec ?? 0
})

const deviceBadge = computed(() => {
  const st = appState.overview?.device.deviceState ?? 'off'
  if (st === 'ready' && liveGraceSec.value > 0) {
    return {
      label: `剩余 ${formatGrace(liveGraceSec.value)} 关机`,
      cls: 'bg-[var(--warning-soft)] text-[var(--warning)]',
    }
  }
  const map: Record<string, { label: string; cls: string }> = {
    off: { label: '休眠中', cls: 'bg-[var(--bg-surface-hover)] text-[var(--text-secondary)]' },
    booting: { label: '唤醒中…', cls: 'bg-[var(--warning-soft)] text-[var(--warning)]' },
    ready: { label: '设备在线', cls: 'bg-[var(--success-soft)] text-[var(--success)]' },
    stopping: { label: '关机中…', cls: 'bg-[var(--warning-soft)] text-[var(--warning)]' },
    fault: { label: '设备异常', cls: 'bg-[var(--danger-soft)] text-[var(--danger)]' },
  }
  return map[st] ?? map.off
})

function formatGrace(sec: number): string {
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

function formatTime(ms: number): string {
  const d = new Date(ms)
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

function handleSelectStep(stepId: string) {
  selectedStepId.value = stepId
  if (window.innerWidth < 1024) {
    mobileDrawerOpen.value = true
  }
}

function updateStepParam(key: string, value: unknown) {
  const st = selectedStep.value
  if (!st) return
  st.params = { ...st.params, [key]: value }
}

async function handleOpenGame() {
  busyAction.value = 'open-game'
  try {
    const lease = await api.openGame(clientId.value)
    startLeaseHeartbeat(lease)
    showToast('已唤醒设备并启动 B 服明日方舟', 'success')
    await router.push('/screen')
  } catch (err) {
    showToast(err instanceof Error ? err.message : '打开游戏失败', 'error')
  } finally {
    busyAction.value = ''
  }
}

async function handleOpenScreen() {
  busyAction.value = 'open-screen'
  try {
    const lease = await api.openScreen(clientId.value)
    startLeaseHeartbeat(lease)
    await router.push('/screen')
  } catch (err) {
    showToast(err instanceof Error ? err.message : '打开屏幕失败', 'error')
  } finally {
    busyAction.value = ''
  }
}

async function handleOpenVM() {
  busyAction.value = 'open-vm'
  try {
    await api.openVM()
    await refreshOverview()
    showToast('安卓虚拟机已启动并保持在线', 'success')
  } catch (err) {
    showToast(err instanceof Error ? err.message : '打开安卓虚拟机失败', 'error')
  } finally {
    busyAction.value = ''
  }
}

async function executeLinkStart(bypassExclusiveCheck = false) {
  if (enabledStepCount.value === 0) {
    showToast('请至少勾选一个功能步骤', 'error')
    return
  }
  if (
    !bypassExclusiveCheck &&
    appState.overview?.exclusiveWindow?.active &&
    appState.overview.exclusiveWindow.kind === 'date_schedule'
  ) {
    exclusiveConfirmOpen.value = true
    return
  }
  exclusiveConfirmOpen.value = false
  busyAction.value = 'link-start'
  try {
    const payload: VisualTaskPayload = {
      schemaVersion: 2,
      postAction: draftPostAction.value,
      steps: draftSteps.value,
    }
    const baseName =
      selectedTaskKey.value === NEW_TASK_VALUE
        ? '首页一键长草'
        : visualTasks.value.find((t) => t.id === selectedTaskKey.value)?.name ?? '首页一键长草'
    await api.runEphemeral(baseName, payload, bypassExclusiveCheck)
    showToast('已启动本次任务', 'success')
    await refreshOverview()
  } catch (err) {
    const isExclusiveConflict =
      err instanceof ApiError &&
      err.status === 409 &&
      typeof err.payload === 'object' &&
      err.payload !== null &&
      (err.payload as Record<string, unknown>).error === 'exclusive_window_active'
    if (isExclusiveConflict && !bypassExclusiveCheck) {
      await refreshOverview()
      exclusiveConfirmOpen.value = true
      return
    }
    showToast(err instanceof Error ? err.message : '启动任务失败', 'error')
  } finally {
    busyAction.value = ''
  }
}

function openSaveTaskModal() {
  if (selectedTaskKey.value === NEW_TASK_VALUE) {
    saveModal.value = { mode: 'new', name: '', error: '' }
    return
  }
  const existing = visualTasks.value.find((t) => t.id === selectedTaskKey.value)
  if (!existing) {
    saveModal.value = { mode: 'new', name: '', error: '' }
    return
  }
  saveModal.value = {
    mode: 'overwrite',
    taskId: existing.id,
    taskName: existing.name,
  }
}

function validateNewTaskName(raw: string): string | null {
  const name = raw.trim()
  if (!name) return '请输入任务名称，不能为空'
  if (name === '新任务') return '拒绝保存：不能直接命名为保留名称「新任务」'
  if (/[\\/:*?"<>|]/.test(name)) return '任务名称包含非法字符（禁止 \\ / : * ? " < > |）'
  if (appState.tasks.some((t) => t.name.trim().toLowerCase() === name.toLowerCase())) {
    return `任务名「${name}」已存在（含归档任务，不区分大小写），请更换其他名称`
  }
  return null
}

async function confirmSaveTask() {
  const modal = saveModal.value
  if (!modal || busyAction.value !== '') return
  const payload: VisualTaskPayload = {
    schemaVersion: 2,
    postAction: draftPostAction.value,
    steps: draftSteps.value,
  }
  if (modal.mode === 'new') {
    const err = validateNewTaskName(modal.name)
    if (err) {
      modal.error = err
      return
    }
    busyAction.value = 'save-task'
    try {
      const created = await api.createTask({
        name: modal.name.trim(),
        mode: 'visual',
        defaultLocalTime: '00:00',
        visual: payload,
      })
      await refreshTasksAndPlans()
      selectedTaskKey.value = created.id
      saveModal.value = null
      showToast(`已保存新任务「${created.name}」`, 'success')
    } catch (e) {
      modal.error = e instanceof Error ? e.message : '保存失败'
    } finally {
      busyAction.value = ''
    }
  } else {
    busyAction.value = 'save-task'
    try {
      const existing = visualTasks.value.find((t) => t.id === modal.taskId)
      await api.updateTask(modal.taskId, {
        name: modal.taskName,
        mode: 'visual',
        defaultLocalTime: existing?.defaultLocalTime || '00:00',
        visual: payload,
      })
      await refreshTasksAndPlans()
      saveModal.value = null
      showToast(`已更新任务「${modal.taskName}」`, 'success')
    } catch (e) {
      showToast(e instanceof Error ? e.message : '更新失败', 'error')
    } finally {
      busyAction.value = ''
    }
  }
}

async function openRunLogs(runId: string, taskName: string) {
  try {
    const data = await api.runLogs(runId)
    logModal.value = {
      runName: taskName,
      stdout: (data.stdout ?? '').trim(),
      stderr: (data.stderr ?? '').trim(),
    }
  } catch (err) {
    showToast(err instanceof Error ? err.message : '加载运行日志失败', 'error')
  }
}

function statusBadge(status: string) {
  switch (status) {
    case 'succeeded':
      return { label: '成功', cls: 'bg-[var(--success-soft)] text-[var(--success)]' }
    case 'running':
      return { label: '运行中', cls: 'bg-[var(--accent-soft)] text-[var(--accent)]' }
    case 'queued':
      return { label: '排队中', cls: 'bg-[var(--warning-soft)] text-[var(--warning)]' }
    case 'failed':
      return { label: '失败', cls: 'bg-[var(--danger-soft)] text-[var(--danger)]' }
    default:
      return { label: status, cls: 'bg-[var(--bg-surface-hover)] text-[var(--text-secondary)]' }
  }
}
</script>

<template>
  <div class="flex flex-1 flex-col">
    <!-- Grounded Square Fixed Top Bar (0px border-radius, full-bleed) -->
    <header class="ez-shell-square sticky top-0 z-20 border-b px-4 py-3 lg:px-6">
      <div class="flex w-full flex-col gap-2.5 lg:flex-row lg:items-center lg:justify-between">
        <div class="flex min-h-[28px] flex-wrap items-center gap-2.5">
          <span class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-semibold transition-colors duration-200" :class="deviceBadge.cls">
            <span class="h-2 w-2 rounded-full bg-current" />
            {{ deviceBadge.label }}
          </span>

          <!-- Smooth iOS Status Transition ("设备在线" <-> "任务运行") -->
          <Transition name="ios-status" mode="out-in">
            <div
              v-if="appState.overview?.liveProgress"
              :key="statusSummaryKey"
              class="inline-flex items-center gap-2 rounded-full bg-[var(--accent-soft)] px-3 py-1 text-xs font-medium text-[var(--accent)]"
            >
              <span class="h-2 w-2 animate-pulse rounded-full bg-[var(--accent)]" />
              <span v-if="appState.overview.liveProgress.confidence === 'high'">
                正在运行：<strong>{{ appState.overview.liveProgress.displayName }}</strong>
                ({{ appState.overview.liveProgress.ordinal }}/{{ appState.overview.liveProgress.totalSteps }})
              </span>
              <span v-else>任务运行中 · 详细进度同步中</span>
              <span class="tabular-nums opacity-80">{{ formatGrace(appState.overview.liveProgress.elapsedSec) }}</span>
            </div>

            <span
              v-else-if="liveGraceSec > 0"
              key="grace"
              class="inline-flex items-center gap-1.5 rounded-full bg-[var(--warning-soft)] px-2.5 py-1 text-xs tabular-nums text-[var(--warning)]"
            >
              <Clock class="h-3.5 w-3.5" />
              剩余 {{ formatGrace(liveGraceSec) }} 关机
            </span>
          </Transition>

          <span
            v-if="(appState.overview?.queuedCount ?? 0) > 0"
            class="rounded-full bg-[var(--bg-surface-hover)] px-2.5 py-1 text-xs text-[var(--text-secondary)]"
          >
            队列等待 {{ appState.overview?.queuedCount }} 项
          </span>
        </div>

        <!-- Quick Actions -->
        <div class="flex flex-wrap items-center gap-2">
          <button
            type="button"
            :disabled="busyAction !== ''"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] bg-[var(--accent)] px-3.5 py-1.5 text-xs font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-60"
            @click="handleOpenGame"
          >
            <Gamepad2 class="h-4 w-4" />
            {{ busyAction === 'open-game' ? '正在唤醒游戏…' : '打开游戏' }}
          </button>

          <button
            type="button"
            :disabled="busyAction !== ''"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3.5 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-60"
            @click="handleOpenScreen"
          >
            <Monitor class="h-4 w-4" />
            打开屏幕
          </button>

          <button
            type="button"
            :disabled="busyAction !== ''"
            class="ez-press inline-flex cursor-pointer items-center gap-1.5 rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3.5 py-1.5 text-xs font-medium text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-60"
            @click="handleOpenVM"
          >
            <Smartphone class="h-4 w-4" />
            {{ busyAction === 'open-vm' ? '正在启动虚拟机…' : '打开安卓虚拟机' }}
          </button>
        </div>
      </div>
    </header>

    <!-- Main Scrollable Content (Full-Width Stretch) -->
    <div class="w-full space-y-4 p-4 lg:p-6">
      <OnboardingWizard @test="focusQuickRun" />
      <div class="grid grid-cols-1 gap-4 lg:grid-cols-12">
        <!-- Left: 一键长草 (defaults to "新任务", 2-row bottom footer with gray "保存任务") -->
        <section ref="quickRun" tabindex="-1" class="ez-card flex scroll-mt-44 flex-col p-4 lg:col-span-5 lg:scroll-mt-20">
          <div class="mb-3 flex items-center justify-between gap-2">
            <h2 class="text-sm font-bold text-[var(--text-primary)]">一键长草</h2>

            <IosSelect
              :model-value="selectedTaskKey"
              :options="taskSelectOptions"
              @change="handleTaskDropdownChange(String($event))"
            />
          </div>

          <ChecklistEditor
            v-model:steps="draftSteps"
            v-model:post-action="draftPostAction"
            :schemas="appState.schemas"
            :selected-step-id="selectedStepId"
            :show-post-action="true"
            @select-step="handleSelectStep"
            @reset-defaults="resetToDefaultNewTask"
          >
            <template #footer-actions>
              <div class="flex gap-2">
                <button
                  type="button"
                  :disabled="busyAction !== ''"
                  class="ez-press flex-1 cursor-pointer rounded-[var(--radius-control)] bg-[var(--accent)] py-2.5 text-sm font-bold tracking-wide text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-60"
                  @click="executeLinkStart(false)"
                >
                  {{ busyAction === 'link-start' ? '正在启动…' : `Link Start! (${enabledStepCount}/${draftSteps.length})` }}
                </button>
                <button
                  type="button"
                  :disabled="busyAction !== ''"
                  class="ez-press cursor-pointer rounded-[var(--radius-control)] border border-[var(--border-strong)] bg-[var(--bg-surface-hover)] px-3.5 py-2.5 text-xs font-semibold text-[var(--text-secondary)] hover:text-[var(--text-primary)] disabled:opacity-60"
                  @click="openSaveTaskModal"
                >
                  保存任务
                </button>
              </div>
            </template>
          </ChecklistEditor>
        </section>

        <!-- Right: MAA PC Aligned Parameter Panel + Combat Briefing -->
        <div class="flex flex-col gap-4 lg:col-span-7">
          <section class="ez-card hidden p-4 lg:block">
            <SchemaForm
              v-if="selectedStep && selectedDef"
              :definition="selectedDef"
              :params="selectedStep.params"
              @update="updateStepParam"
            />
            <div v-else class="py-12 text-center text-xs text-[var(--text-muted)]">
              点击左侧任意步骤旁的齿轮图标，展开对应 MAA 参数配置
            </div>
          </section>

          <!-- Combat Briefing / Daily Stage Tips (PRTS Wiki Catalog Ready) -->
          <section class="ez-card p-4">
            <div class="mb-2.5 flex items-center justify-between">
              <div class="flex items-center gap-1.5">
                <Sparkles class="h-4 w-4 text-[var(--accent)]" />
                <h3 class="text-sm font-semibold text-[var(--text-primary)]">作战日报 · 今日关卡小提示</h3>
              </div>
              <span
                class="rounded px-2 py-0.5 text-[10px] font-medium"
                :class="
                  (appState.overview?.dailyTips ?? []).some((t) => t.source === 'prts')
                    ? 'bg-[var(--success-soft)] text-[var(--success)]'
                    : 'bg-[var(--bg-surface-hover)] text-[var(--text-muted)]'
                "
              >
                {{ (appState.overview?.dailyTips ?? []).some((t) => t.source === 'prts') ? 'PRTS 活动已同步' : 'PRTS 同步就绪' }}
              </span>
            </div>
            <div v-if="(appState.overview?.dailyTips ?? []).length > 0" class="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <div
                v-for="tip in appState.overview?.dailyTips ?? []"
                :key="`${tip.code}-${tip.title}`"
                class="ez-card-subtle px-3 py-2"
                :class="tip.stageDrops?.length ? 'sm:col-span-2' : ''"
              >
                <div class="flex items-center justify-between gap-1.5 text-xs font-semibold text-[var(--text-primary)]">
                  <div class="truncate">
                    <span class="mr-1.5 font-mono text-[var(--accent)]">{{ tip.code }}:</span>
                    <span>{{ tip.title }}</span>
                  </div>
                  <div class="flex shrink-0 items-center gap-1.5">
                    <span class="font-mono text-[10px] font-normal text-[var(--text-muted)]">
                      {{ tip.description }}
                    </span>
                    <span
                      v-if="tip.source === 'prts'"
                      class="rounded bg-[var(--accent-soft)] px-1.5 py-0.5 text-[9.5px] font-semibold text-[var(--accent)]"
                    >
                      PRTS
                    </span>
                  </div>
                </div>
                <div v-if="tip.stageDrops?.length" class="mt-2 grid grid-cols-1 gap-1 sm:grid-cols-3">
                  <div
                    v-for="drop in tip.stageDrops"
                    :key="`${tip.code}-${drop.stage}-${drop.material}`"
                    class="flex items-center justify-between gap-1.5 rounded-md border px-2 py-1 text-[11px]"
                    :class="
                      drop.special
                        ? 'border-[var(--warning)]/40 bg-[var(--warning-soft)]/50'
                        : 'border-[var(--border-subtle)] bg-[var(--bg-surface)]'
                    "
                  >
                    <div class="flex min-w-0 items-center gap-1.5">
                      <span class="shrink-0 font-mono font-bold text-[var(--accent)]">{{ drop.stage }}:</span>
                      <span class="truncate font-medium text-[var(--text-primary)]">{{ drop.material }}</span>
                    </div>
                    <span
                      v-if="drop.special"
                      class="shrink-0 rounded bg-[var(--warning-soft)] px-1.5 py-0.5 text-[9.5px] font-semibold text-[var(--warning)]"
                    >
                      {{ drop.special }}
                    </span>
                  </div>
                </div>
                <p v-else class="mt-1 text-[11px] text-[var(--text-muted)]">暂无活动关卡掉落数据</p>
              </div>
            </div>
            <p v-else class="py-2 text-xs text-[var(--text-muted)]">
              当前暂无进行中的 SideStory 活动
            </p>
          </section>

          <!-- Compact Live MAA Output Stream (bounded height & line count) -->
          <section class="ez-card flex flex-col p-4">
            <div class="mb-2 flex items-center justify-between gap-2">
              <div class="flex items-center gap-1.5">
                <Terminal class="h-4 w-4 text-[var(--accent)]" />
                <h3 class="text-sm font-semibold text-[var(--text-primary)]">实时 MAA 输出</h3>
                <span
                  v-if="appState.overview?.liveProgress"
                  class="inline-flex items-center gap-1 rounded-full bg-[var(--accent-soft)] px-2 py-0.5 text-[10px] font-semibold text-[var(--accent)]"
                >
                  <span class="h-1.5 w-1.5 animate-pulse rounded-full bg-[var(--accent)]" />
                  运行中
                </span>
                <span
                  v-else
                  class="rounded px-1.5 py-0.5 font-mono text-[10px] text-[var(--text-muted)]"
                >
                  {{ overviewLiveLogs.length }}/{{ OVERVIEW_MAX_LIVE_LINES }} 行
                </span>
              </div>
              <div class="flex items-center gap-3">
                <button
                  v-if="appState.liveLogs.length > 0"
                  type="button"
                  class="cursor-pointer text-xs text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
                  @click="appState.liveLogs.splice(0)"
                >
                  清空
                </button>
                <button
                  type="button"
                  class="cursor-pointer text-xs text-[var(--accent)] hover:underline"
                  @click="router.push('/incidents')"
                >
                  完整日志 →
                </button>
              </div>
            </div>
            <div
              ref="liveLogBoxRef"
              class="h-[210px] overflow-auto rounded-lg bg-[#0a0f18] p-2.5 font-mono text-[11px] leading-relaxed text-slate-300"
            >
              <div v-if="overviewLiveLogs.length === 0" class="text-slate-500">
                等待实时任务输出…（启动任务后将流式展示最近 {{ OVERVIEW_MAX_LIVE_LINES }} 行 MAA 日志）
              </div>
              <div v-for="(line, i) in overviewLiveLogs" :key="i" class="whitespace-pre-wrap break-all">
                {{ line }}
              </div>
            </div>
          </section>
        </div>
      </div>

      <!-- Recent Battle Reports -->
      <section class="ez-card p-4">
        <div class="mb-3 flex items-center justify-between">
          <h3 class="text-sm font-semibold text-[var(--text-primary)]">最近战报</h3>
          <button
            type="button"
            class="cursor-pointer text-xs text-[var(--accent)] hover:underline"
            @click="router.push('/incidents')"
          >
            查看故障与日志 →
          </button>
        </div>

        <div v-if="(appState.overview?.recentRuns?.length ?? 0) === 0" class="py-6 text-center text-xs text-[var(--text-muted)]">
          暂无执行记录，点击上方「Link Start!」即可体验单次任务运行
        </div>

        <div v-else>
          <div class="hidden overflow-x-auto sm:block">
            <table class="w-full text-left text-xs">
              <thead class="border-b border-[var(--border-subtle)] text-[var(--text-muted)]">
                <tr>
                  <th class="pb-2 font-medium">时间</th>
                  <th class="pb-2 font-medium">任务</th>
                  <th class="pb-2 font-medium">来源</th>
                  <th class="pb-2 font-medium">状态</th>
                  <th class="pb-2 font-medium">进度</th>
                  <th class="pb-2 font-medium text-right">耗时</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-[var(--border-subtle)]">
                <tr
                  v-for="run in appState.overview?.recentRuns ?? []"
                  :key="run.id"
                  class="cursor-pointer hover:bg-[var(--bg-surface-hover)]/50"
                  @click="openRunLogs(run.id, run.taskName)"
                >
                  <td class="py-2.5 tabular-nums text-[var(--text-secondary)]">{{ formatTime(run.createdAt) }}</td>
                  <td class="py-2.5 font-medium text-[var(--text-primary)]">{{ run.taskName }}</td>
                  <td class="py-2.5 text-[var(--text-secondary)]">
                    {{ run.origin === 'schedule' ? '定时' : run.origin === 'overview_ephemeral' ? '临时' : '手动' }}
                  </td>
                  <td class="py-2.5">
                    <span class="rounded-full px-2 py-0.5 text-[11px] font-medium" :class="statusBadge(run.status).cls">
                      {{ statusBadge(run.status).label }}
                    </span>
                  </td>
                  <td class="py-2.5 tabular-nums text-[var(--text-secondary)]">
                    {{ run.completedSteps }}/{{ run.totalSteps || '-' }}
                  </td>
                  <td class="py-2.5 text-right tabular-nums text-[var(--text-secondary)]">
                    {{ run.durationSec ? `${run.durationSec}s` : '-' }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <div class="space-y-2 sm:hidden">
            <div
              v-for="run in appState.overview?.recentRuns ?? []"
              :key="run.id"
              class="ez-card-subtle cursor-pointer p-2.5"
              @click="openRunLogs(run.id, run.taskName)"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="truncate text-xs font-semibold text-[var(--text-primary)]">{{ run.taskName }}</span>
                <span class="shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium" :class="statusBadge(run.status).cls">
                  {{ statusBadge(run.status).label }}
                </span>
              </div>
              <div class="mt-1 flex items-center justify-between text-[11px] tabular-nums text-[var(--text-secondary)]">
                <span>{{ formatTime(run.createdAt) }}</span>
                <span>{{ run.completedSteps }}/{{ run.totalSteps || '-' }} 步 · {{ run.durationSec ? `${run.durationSec}s` : '-' }}</span>
              </div>
            </div>
          </div>
        </div>
      </section>
    </div>

    <!-- Centered iOS Save Task Modal (Overwrite confirmation vs New Task name validation) -->
    <Transition name="ios-pop">
      <div v-if="saveModal" class="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4 backdrop-blur-[2px]" @click.self="saveModal = null">
        <div class="ez-card w-full max-w-sm space-y-4 p-5" style="box-shadow: var(--shadow-popover)">
          <template v-if="saveModal.mode === 'overwrite'">
            <h3 class="text-sm font-bold text-[var(--text-primary)]">确认修改已有任务</h3>
            <p class="text-xs leading-relaxed text-[var(--text-secondary)]">
              即将修改任务 <strong class="text-[var(--text-primary)]">「{{ saveModal.taskName }}」</strong>，是否确定保存覆盖？
            </p>
          </template>

          <template v-else>
            <h3 class="text-sm font-bold text-[var(--text-primary)]">保存为新任务</h3>
            <div class="space-y-1.5">
              <label class="text-xs text-[var(--text-secondary)]">请设定新任务名称（不可为空、重名或命名为「新任务」）</label>
              <input
                v-model="saveModal.name"
                type="text"
                autofocus
                placeholder="例如：活动刷材料日常"
                class="w-full rounded-[var(--radius-control)] border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-3 py-2 text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
                @input="saveModal.error = ''"
                @keydown.enter.prevent="confirmSaveTask"
              />
              <p v-if="saveModal.error" class="rounded-lg bg-[var(--danger-soft)] px-2.5 py-1.5 text-[11px] font-medium text-[var(--danger)]">
                {{ saveModal.error }}
              </p>
            </div>
          </template>

          <div class="flex justify-end gap-2 pt-1">
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] px-3.5 py-1.5 text-xs font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]"
              @click="saveModal = null"
            >
              取消
            </button>
            <button
              type="button"
              :disabled="busyAction !== ''"
              class="ez-press cursor-pointer rounded-lg bg-[var(--accent)] px-4 py-1.5 text-xs font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
              @click="confirmSaveTask"
            >
              {{ saveModal.mode === 'overwrite' ? '确定修改' : '确认保存' }}
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- Exclusive Window Lightweight Confirmation Modal -->
    <Transition name="ios-pop">
      <div v-if="exclusiveConfirmOpen" class="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4 backdrop-blur-[2px]" @click.self="exclusiveConfirmOpen = false">
        <div class="ez-card w-full max-w-sm space-y-4 p-5" style="box-shadow: var(--shadow-popover)">
          <h3 class="text-sm font-bold text-[var(--text-primary)]">当前处于排班独占期</h3>
          <p class="text-xs leading-relaxed text-[var(--text-secondary)]">
            当前生效排班块「{{ appState.overview?.exclusiveWindow?.blockName || '生效排班' }}」正在独占周期内，是否仍强制插入运行本次临时任务？
          </p>
          <div class="flex justify-end gap-2">
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] px-3.5 py-1.5 text-xs text-[var(--text-secondary)]"
              @click="exclusiveConfirmOpen = false"
            >
              取消
            </button>
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg bg-[var(--warning)] px-4 py-1.5 text-xs font-semibold text-slate-950"
              @click="executeLinkStart(true)"
            >
              强制运行本次任务
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- Run Log Modal -->
    <Transition name="ios-pop">
      <div v-if="logModal" class="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4" @click.self="logModal = null">
        <div class="ez-card flex max-h-[82vh] w-full max-w-2xl flex-col p-4" style="box-shadow: var(--shadow-popover)">
          <div class="mb-2 flex items-center justify-between border-b border-[var(--border-subtle)] pb-2">
            <h4 class="text-sm font-bold text-[var(--text-primary)]">运行日志 · {{ logModal.runName }}</h4>
            <button type="button" class="cursor-pointer rounded p-1 text-[var(--text-secondary)]" @click="logModal = null">
              <X class="h-4 w-4" />
            </button>
          </div>
          <pre class="flex-1 overflow-auto whitespace-pre-wrap rounded-lg bg-[#0a0f18] p-3 font-mono text-[11px] text-slate-300">{{ [logModal.stderr, logModal.stdout].filter(Boolean).join('\n\n') || '（无日志输出）' }}</pre>
        </div>
      </div>
    </Transition>

    <!-- Mobile Step Settings Drawer -->
    <Transition name="ios-pop">
      <div v-if="mobileDrawerOpen && selectedStep && selectedDef" class="fixed inset-0 z-50 flex items-end bg-black/50 lg:hidden" @click.self="mobileDrawerOpen = false">
        <div class="ez-card max-h-[82vh] w-full overflow-y-auto rounded-b-none p-4">
          <div class="mb-2 flex justify-end">
            <button
              type="button"
              class="cursor-pointer rounded-lg p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]"
              @click="mobileDrawerOpen = false"
            >
              <X class="h-5 w-5" />
            </button>
          </div>
          <SchemaForm :definition="selectedDef" :params="selectedStep.params" @update="updateStepParam" />
        </div>
      </div>
    </Transition>
  </div>
</template>
