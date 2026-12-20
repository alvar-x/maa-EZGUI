<script setup lang="ts">
import { computed, nextTick, onActivated, onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import { ArrowDown, Check, CheckCircle2, Sparkles, Trash2, X } from 'lucide-vue-next'
import FlowArrowIcon from '@/components/icons/FlowArrowIcon.vue'
import { api, ApiError } from '@/api/client'
import {
  appState,
  buildCanonical8Steps,
  clearDraftSnapshots,
  fetchDateSchedule,
  clearFailedSnapshotWrites,
  materializeSnapshots,
  planById,
  rememberSnapshot,
  taskById,
  refreshOverview,
  refreshSequence,
  refreshTasksAndPlans,
  showToast,
} from '@/core/state'
import {
  collapseAdjacentChain,
  STEP_SHORT_NAME,
  WEEKDAY_LABELS,
  type ActiveSequence,
  type CollapsedChainNode,
  type DateScheduleEntry,
  type DateScheduleInstance,
  type Plan,
  type PlanEntry,
  type PlanEntryOverride,
  type PostAction,
  type RepeatMode,
  type SequenceBlock,
  type SequenceBlockKind,
  type SingleTask,
  type StepDefinition,
  type StepInstance,
} from '@/core/types'
import ChecklistEditor from '@/components/ChecklistEditor.vue'
import SchemaForm from '@/ui/SchemaForm.vue'
import IosTimePicker from '@/components/IosTimePicker.vue'
import IosSelect from '@/components/IosSelect.vue'
import TaskBlockCard, { type EditableSlotItem, type PickUpEvent } from '@/components/TaskBlockCard.vue'
import ContextMenu, { type ContextMenuItem } from '@/components/ContextMenu.vue'
import DateScheduleSection, { type WeeklyDayDragPayload } from '@/components/DateScheduleSection.vue'

const REPEAT_MODE_OPTIONS = [
  { value: 'loop', label: '循环' },
  { value: 'once', label: '单次' },
  { value: 'once_remove', label: '单次，运行后删除' },
]

// Monday (1) -> Saturday (6) -> Sunday (0)
const WEEKDAY_ORDER = [1, 2, 3, 4, 5, 6, 0] as const
const WEEKDAY_OPTIONS = WEEKDAY_ORDER.map((idx) => ({ value: idx, label: WEEKDAY_LABELS[idx] }))

function weekdayRank(wd?: number): number {
  const v = wd ?? 1
  return v === 0 ? 7 : v
}

// ==================== Resizable Left/Right Split Pane ====================
const SPLIT_STORAGE_KEY = 'maa-ezgui-tasks-left-width'
const splitContainerEl = ref<HTMLElement | null>(null)
const isDesktopLg = ref(typeof window !== 'undefined' ? window.innerWidth >= 1024 : true)
const leftPanePx = ref<number>(330)
const resizingSplit = ref(false)

function loadSavedSplitWidth() {
  try {
    const raw = Number(localStorage.getItem(SPLIT_STORAGE_KEY))
    if (Number.isFinite(raw) && raw >= 280 && raw <= 1200) {
      leftPanePx.value = raw
    }
  } catch {
    // ignore
  }
}

const effectiveLeftStyle = computed(() => {
  if (!isDesktopLg.value) return {}
  const minW = paramPanelOpen.value ? 560 : 280
  const w = Math.max(minW, leftPanePx.value)
  return {
    width: `${w}px`,
    transition: resizingSplit.value ? 'none' : 'width var(--dur-drawer) var(--ease-drawer)',
  }
})

function startSplitResize(e: PointerEvent) {
  if (e.button !== 0 || !splitContainerEl.value) return
  e.preventDefault()
  resizingSplit.value = true
  document.body.style.cursor = 'col-resize'
  document.body.style.userSelect = 'none'
  window.addEventListener('pointermove', onSplitPointerMove)
  window.addEventListener('pointerup', stopSplitResize)
  window.addEventListener('pointercancel', stopSplitResize)
}

function onSplitPointerMove(e: PointerEvent) {
  if (!resizingSplit.value || !splitContainerEl.value) return
  const rect = splitContainerEl.value.getBoundingClientRect()
  const minW = paramPanelOpen.value ? 520 : 270
  const maxW = Math.max(minW, Math.floor(rect.width * 0.7))
  const next = Math.min(maxW, Math.max(minW, Math.round(e.clientX - rect.left)))
  leftPanePx.value = next
}

function stopSplitResize() {
  if (!resizingSplit.value) return
  resizingSplit.value = false
  document.body.style.cursor = ''
  document.body.style.userSelect = ''
  window.removeEventListener('pointermove', onSplitPointerMove)
  window.removeEventListener('pointerup', stopSplitResize)
  window.removeEventListener('pointercancel', stopSplitResize)
  try {
    localStorage.setItem(SPLIT_STORAGE_KEY, String(leftPanePx.value))
  } catch {
    // ignore
  }
}

function onWindowResize() {
  isDesktopLg.value = window.innerWidth >= 1024
  updateSheetDepth()
}

// Both workspaces use page scrolling. The sticky handle follows the leading
// edge of the sheet, staying within reach even when the planner is very tall.
const workspaceEl = ref<HTMLElement | null>(null)
const headerEl = ref<HTMLElement | null>(null)
const plansEl = ref<HTMLElement | null>(null)
const handleEl = ref<HTMLButtonElement | null>(null)
const sheetEl = ref<HTMLElement | null>(null)
const sheetRaised = ref(false)
let workspaceObserver: ResizeObserver | undefined
let scrollFrame = 0

function measureWorkspace() {
  const root = workspaceEl.value
  if (!root || !headerEl.value || !plansEl.value) return
  root.style.setProperty('--tasks-sticky-top', `${headerEl.value.getBoundingClientRect().height}px`)
  root.style.setProperty('--tasks-plans-height', `${plansEl.value.getBoundingClientRect().height}px`)
  updateSheetDepth()
  if (heldDrag.value?.phase === 'holding') onHeldScroll()
  dateSectionRef.value?.updateTrimBounds()
}

function distanceToDock() {
  // The sheet body stays in flow even when the handle is pinned to either edge.
  return sheetEl.value!.getBoundingClientRect().top - handleEl.value!.offsetHeight - headerEl.value!.getBoundingClientRect().height
}

function updateSheetDepth() {
  const plans = plansEl.value
  if (!plans || !headerEl.value || !sheetEl.value || !handleEl.value) return
  const distance = distanceToDock()
  // Keep keyboard navigation out of the covered planner, preserving its draft.
  const docked = distance <= 1
  if (plans.inert !== docked) plans.inert = docked
  const travel = Math.max(1, plans.getBoundingClientRect().bottom - headerEl.value.getBoundingClientRect().height)
  const progress = docked ? 1 : Math.max(0, 1 - distance / travel)
  sheetRaised.value = progress >= 0.5
  const depth = 1 - (1 - progress) ** 2
  plans.style.setProperty('--tasks-depth', String(depth))
  handleEl.value.style.setProperty('--tasks-radius', `${16 * (1 - progress)}px`)
}

function cancelSheetScroll() {
  cancelAnimationFrame(scrollFrame)
  scrollFrame = 0
}

function toggleSheet() {
  cancelSheetScroll()
  const start = window.scrollY
  const raise = !sheetRaised.value
  const destination = () => raise ? window.scrollY + distanceToDock() : 0
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
    window.scrollTo({ top: destination(), behavior: 'instant' })
    return
  }
  const started = performance.now()
  function glide(now: number) {
    const t = Math.min(1, Math.max(0, (now - started) / 520))
    const top = start + (destination() - start) * (1 - (1 - t) ** 3)
    window.scrollTo({ top, behavior: 'instant' })
    scrollFrame = t < 1 ? requestAnimationFrame(glide) : 0
  }
  scrollFrame = requestAnimationFrame(glide)
}

const dateSectionRef = ref<InstanceType<typeof DateScheduleSection> | null>(null)

// ==================== Apple-style Physical Hand-Held Drag & Magnetic Snap ====================
type EditorKind = 'single' | 'daily' | 'weekly'
type SlotSource = 'weekly-slot' | 'date-slot-sub' | 'date-weekly-day'
interface DragPayload {
  source: 'library' | 'editor' | 'sequence' | 'daily-composer' | 'weekly-composer' | 'date-temp' | 'date-board' | SlotSource
  kind: SequenceBlockKind
  id: string // date-board uses the placed entry ID, library uses the template ID
  templateId?: string // underlying taskId / dailyPlanId when id is a placed instance ID
  name: string
  localTime?: string
  startDate?: string
  endDate?: string
  index?: number
  placedId?: string
  override?: PlanEntryOverride
  originEntryId?: string
  originDate?: string
  originSlotId?: string
  removeSlot?: () => void
  snapshot?: SingleTask | Plan
  weeklyTransferMeta?: { activeDays: number; hasWeekdayTimeConflict: boolean; empty: boolean }
  cardKey: string
}

interface HeldDragState {
  payload: DragPayload
  timeLabel: string
  x: number
  y: number
  offsetX: number
  offsetY: number
  width: number
  height: number
  sourceRect: { left: number; top: number; width: number; height: number }
  phase: 'holding' | 'snapping' | 'returning'
  snapRect?: { left: number; top: number; width: number; height: number }
  hoverZone:
    | ''
    | 'sequence'
    | 'single-editor'
    | 'daily-composer'
    | 'weekly-composer'
    | 'weekly-entry'
    | 'date-board'
    | 'library-trash'
    | 'edge-left'
  hoverEntryId: string
  hoverInsertIndex: number
  statusBadge: '' | 'ok' | 'forbidden'
  statusText: string
}

const heldDrag = ref<HeldDragState | null>(null)
const heldCardEl = ref<HTMLElement | null>(null)
let shrinkAnimation: Animation | undefined
let sheetHoverTimer: ReturnType<typeof setTimeout> | undefined
const edgeBounds = ref({ left: 0, top: 0, width: 0 })
const trimDrag = computed(() => dateSectionRef.value?.trimDrag)
const edgeActive = computed(() => trimDrag.value?.outside ||
  (heldDrag.value?.hoverZone === 'edge-left' && heldDrag.value.statusBadge === 'ok'))
const libraryTrashActive = computed(() => heldDrag.value?.phase === 'holding'
  && heldDrag.value.hoverZone === 'library-trash' && heldDrag.value.payload.source === 'library')

function isSlotSource(source: DragPayload['source']) {
  return source === 'weekly-slot' || source === 'date-slot-sub' || source === 'date-weekly-day'
}

function edgeAt(clientX: number, clientY: number) {
  const rect = workspaceEl.value?.getBoundingClientRect()
  const header = headerEl.value
  if (!rect || !header) return ''
  const left = rect.left
  const top = Math.max(0, Math.round(header.getBoundingClientRect().bottom))
  const width = Math.max(64, Math.round(rect.width * 0.10))
  edgeBounds.value = { left, top, width }
  return clientY >= top && clientX >= left && clientX <= left + width ? 'edge-left' : ''
}

function edgeHint(drag: DragPayload) {
  if (drag.source === 'editor') return '松手返回编辑器'
  if (drag.source === 'library') return '可用任务拖至此处不做更改'
  if (drag.source === 'date-temp') return '临时排班拖至此处不做更改'
  if (isSlotSource(drag.source) && !drag.removeSlot) return '模板内置任务不可单独移除'
  return ''
}

// A wide source card can be almost entirely offscreen at the drop edges.
const dragHintStyle = computed(() => {
  const d = heldDrag.value
  if (!d) return {}
  const center = d.hoverZone === 'edge-left' ? d.x + d.offsetX : d.x + d.width / 2
  return {
    left: `clamp(110px, ${center}px, calc(100vw - 110px))`,
    top: `clamp(8px, ${d.y + d.height + 8}px, calc(100dvh - 30px))`,
  }
})

const landingItemId = ref<string>('')
const settledItemId = ref<string>('')
let settleTimer: ReturnType<typeof setTimeout> | null = null
let animFinishTimer: ReturnType<typeof setTimeout> | null = null

// ==================== Top Sticky: Active Sequence (Left) & Available Tasks (Right) ====================
const libraryTab = ref<'single' | 'daily' | 'weekly'>('single')
const librarySingleTimeOverrides = ref<Record<string, string>>({})

function effectiveLibrarySingleTime(t: SingleTask): string {
  return librarySingleTimeOverrides.value[t.id] || t.defaultLocalTime || '00:00'
}

const draftSequenceBlocks = ref<SequenceBlock[]>([])
const draftSequenceRepeatMode = ref<RepeatMode>('loop')
const draftBaseRevision = ref<number>(1)
const sequenceDirty = ref(false)
const sequenceConflict = ref(false)
const applyingSequence = ref(false)

const sequenceDropActive = computed(
  () => heldDrag.value?.phase === 'holding' && heldDrag.value.hoverZone === 'sequence' && heldDrag.value.statusBadge === 'ok',
)
const singleDropActive = computed(
  () => heldDrag.value?.phase === 'holding' && heldDrag.value.hoverZone === 'single-editor' && heldDrag.value.statusBadge === 'ok',
)
const dailyDropActive = computed(
  () => heldDrag.value?.phase === 'holding' && heldDrag.value.hoverZone === 'daily-composer' && heldDrag.value.statusBadge === 'ok',
)
const weeklyDropActive = computed(
  () => heldDrag.value?.phase === 'holding' && heldDrag.value.hoverZone === 'weekly-composer' && heldDrag.value.statusBadge === 'ok',
)

function detachDragListeners() {
  shrinkAnimation?.cancel()
  clearTimeout(sheetHoverTimer)
  sheetHoverTimer = undefined
  window.removeEventListener('scroll', onHeldScroll, true)
  window.removeEventListener('pointermove', onHeldPointerMove)
  window.removeEventListener('pointerup', onHeldPointerUp)
  window.removeEventListener('pointercancel', onHeldPointerCancel)
  window.removeEventListener('keydown', onHeldKeyDown)
  window.removeEventListener('blur', onHeldPointerCancel)
  document.body.style.userSelect = ''
  document.body.style.cursor = ''
}

function clearAllDragState() {
  detachDragListeners()
  if (animFinishTimer) {
    clearTimeout(animFinishTimer)
    animFinishTimer = null
  }
  if (settleTimer) {
    clearTimeout(settleTimer)
    settleTimer = null
  }
  heldDrag.value = null
  landingItemId.value = ''
  dateSectionRef.value?.clearBoardHover()
  clearWeeklyEntryHover()
}

onActivated(() => {
  loadSavedSplitWidth()
  workspaceObserver = new ResizeObserver(measureWorkspace)
  for (const el of [headerEl.value, plansEl.value, workspaceEl.value]) {
    if (el) workspaceObserver.observe(el, { box: 'border-box' })
  }
  measureWorkspace()
  window.addEventListener('resize', onWindowResize)
  window.addEventListener('scroll', updateSheetDepth, { passive: true })
  window.addEventListener('wheel', cancelSheetScroll, { passive: true })
  window.addEventListener('pointerdown', cancelSheetScroll, true)
  window.addEventListener('keydown', cancelSheetScroll)
  document.addEventListener('pointerdown', onOverwriteDocPointerDown, true)
  document.addEventListener('keydown', onOverwriteDocKeyDown)
  window.addEventListener('resize', onOverwriteViewportChange)
  window.addEventListener('scroll', onOverwriteViewportChange, true)
})
onDeactivated(() => {
  closeOverwriteConfirm()
  manualExclusiveConfirm.value = null
  pendingDelete.value = undefined
  cancelSheetScroll()
  workspaceObserver?.disconnect()
  window.removeEventListener('scroll', updateSheetDepth)
  window.removeEventListener('wheel', cancelSheetScroll)
  window.removeEventListener('pointerdown', cancelSheetScroll, true)
  window.removeEventListener('keydown', cancelSheetScroll)
  window.removeEventListener('resize', onWindowResize)
  document.removeEventListener('pointerdown', onOverwriteDocPointerDown, true)
  document.removeEventListener('keydown', onOverwriteDocKeyDown)
  window.removeEventListener('resize', onOverwriteViewportChange)
  window.removeEventListener('scroll', onOverwriteViewportChange, true)
  stopSplitResize()
  cancelPendingEntryDrag()
  clearAllDragState()
})
onBeforeUnmount(clearDraftSnapshots)

const maxSeqBlocks = computed(
  () => appState.settings?.settings.maxSequenceBlocks || appState.sequencePreview?.sequence.maxBlocks || 6,
)

const serverSequenceBlocks = computed(() => appState.sequencePreview?.sequence.blocks ?? [])
const timelinePoints = computed(() => appState.sequencePreview?.timeline ?? [])

watch(
  serverSequenceBlocks,
  (list) => {
    for (const blk of list) {
      if (blk.kind === 'date_schedule' && blk.refId && !appState.dateSchedules[blk.refId]) {
        void fetchDateSchedule(blk.refId)
      }
    }
    if (!sequenceDirty.value) {
      draftSequenceBlocks.value = JSON.parse(JSON.stringify(list)) as SequenceBlock[]
      draftSequenceRepeatMode.value = appState.sequencePreview?.sequence.repeatMode || list[0]?.repeatMode || 'loop'
      draftBaseRevision.value = appState.sequencePreview?.sequence.revision ?? 1
    }
  },
  { immediate: true },
)

const visualTasks = computed(() => appState.tasks.filter((t) => t.mode === 'visual' && !t.archived && !t.ephemeral))
const dailyPlans = computed(() => appState.plans.filter((p) => p.plan.kind === 'daily' && !p.plan.ephemeral))
const weeklyPlans = computed(() => appState.plans.filter((p) => p.plan.kind === 'weekly' && !p.plan.ephemeral))
const schemaMap = computed(() => new Map<string, StepDefinition>(appState.schemas.map((s) => [s.id, s])))

function taskNameById(id?: string): string {
  if (!id) return '未命名'
  return taskById(id)?.name ?? id
}

function dailyPlanById(id?: string): Plan | undefined {
  if (!id) return undefined
  return planById(id)
}

function singleTaskChain(t: SingleTask): CollapsedChainNode[] {
  if (t.mode === 'source') return [{ label: 'TOML', times: [] }]
  const items = (t.visual?.steps ?? [])
    .filter((s) => s.enabled)
    .map((s) => ({ time: '', label: STEP_SHORT_NAME[s.definitionId] ?? s.definitionId.slice(0, 2) }))
  return collapseAdjacentChain(items)
}

function dailyPlanChain(p: Plan): CollapsedChainNode[] {
  const sorted = [...p.entries].sort((a, b) => (a.localTime || '00:00').localeCompare(b.localTime || '00:00'))
  return collapseAdjacentChain(
    sorted.map((e) => ({
      time: e.localTime || '00:00',
      label: taskNameById(e.taskId),
    })),
  )
}

function weeklyPlanChain(p: Plan): CollapsedChainNode[] {
  const sorted = [...p.entries].sort((a, b) => {
    const dw = weekdayRank(a.weekday) - weekdayRank(b.weekday)
    if (dw !== 0) return dw
    return earliestEntryTime(a).localeCompare(earliestEntryTime(b))
  })
  return collapseAdjacentChain(
    sorted.map((e) => {
      const wd = e.weekday !== undefined ? WEEKDAY_LABELS[e.weekday] : ''
      if (e.dailyPlanId) {
        const dp = dailyPlanById(e.dailyPlanId)
        return {
          time: wd,
          label: e.override?.displayName || dp?.name || '日任务',
          isHybrid: Boolean(e.override?.insertedTasks?.length),
        }
      }
      return {
        time: `${wd} ${e.localTime || '00:00'}`.trim(),
        label: e.override?.displayName || taskNameById(e.taskId),
      }
    }),
  )
}

function cloneOverride(override?: PlanEntryOverride): PlanEntryOverride | undefined {
  if (!override) return undefined
  return JSON.parse(JSON.stringify(override)) as PlanEntryOverride
}

function hasEffectiveDailyOverride(override?: PlanEntryOverride): boolean {
  if (!override) return false
  return Boolean(
    override.removedSlotIds?.length ||
    override.insertedTasks?.length ||
    Object.keys(override.timeOverrides ?? {}).length,
  )
}

function computeDailyBlockHybridRatio(dailyPlanId: string, override?: PlanEntryOverride): number {
  const insCnt = override?.insertedTasks?.length ?? 0
  if (insCnt === 0) return 0
  const removed = override?.removedSlotIds ?? []
  const baseCnt = dailyPlanById(dailyPlanId)?.entries.filter((e) => !removed.includes(e.id)).length ?? 0
  const total = baseCnt + insCnt
  return total > 0 ? insCnt / total : 0
}

function sequenceBlockChain(blk: SequenceBlock): CollapsedChainNode[] {
  if (blk.kind === 'single') {
    if (blk.override?.compositeTasks?.length) {
      const items = [
        { time: blk.localTime || '08:00', label: taskNameById(blk.refId) },
        ...blk.override.compositeTasks.map((c) => ({ time: c.localTime, label: taskNameById(c.taskId) })),
      ].sort((a, b) => a.time.localeCompare(b.time))
      return collapseAdjacentChain(items)
    }
    const t = taskById(blk.refId)
    return t ? singleTaskChain(t) : []
  }
  if (blk.kind === 'date_schedule') {
    const inst = appState.dateSchedules[blk.refId]
    if (!inst) {
      return blk.startDate && blk.endDate ? [{ label: `${blk.startDate.slice(5)}~${blk.endDate.slice(5)}`, times: [] }] : []
    }
    return inst.entries.slice(0, 6).map((e) => {
      const start = e.date || ''
      const end = e.endDate || ''
      const timeLabel =
        e.kind === 'weekly' && start && end && end !== start
          ? `${start.slice(5)}~${end.slice(5)}`
          : start
            ? start.slice(5)
            : [
                e.weekday !== undefined ? WEEKDAY_LABELS[e.weekday] : inst.startDate ? inst.startDate.slice(5) : '',
                e.localTime || '',
              ]
                .filter(Boolean)
                .join(' ')
      const effectiveKind = e.kind || (e.dailyPlanId ? 'daily' : e.weeklyPlanId ? 'weekly' : 'single')
      return {
        times: timeLabel ? [timeLabel] : [],
        label:
          e.override?.displayName ||
          (effectiveKind === 'single'
            ? taskNameById(e.taskId)
            : effectiveKind === 'daily'
              ? dailyPlanById(e.dailyPlanId)?.name || '日任务'
              : planById(e.weeklyPlanId)?.name || '周任务'),
      }
    })
  }
  const p = planById(blk.refId)
  if (!p) return []
  if (blk.kind === 'daily') {
    const removed = blk.override?.removedSlotIds ?? []
    const timeOverrides = blk.override?.timeOverrides ?? {}
    const items = [
      ...p.entries
        .filter((e) => !removed.includes(e.id))
        .map((e) => ({
          time: timeOverrides[e.id] || e.localTime || '00:00',
          label: taskNameById(e.taskId),
        })),
      ...(blk.override?.insertedTasks?.map((ins) => ({
        time: ins.localTime || '00:00',
        label: taskNameById(ins.taskId),
      })) ?? []),
    ].sort((a, b) => a.time.localeCompare(b.time))
    return collapseAdjacentChain(items)
  }
  return weeklyPlanChain(p)
}

function heldCardTheme(kind: SequenceBlockKind) {
  const colorMap: Record<SequenceBlockKind, { border: string; bg: string }> = {
    single: { border: 'var(--block-single)', bg: 'var(--block-single-soft)' },
    daily: { border: 'var(--block-daily)', bg: 'var(--block-daily-soft)' },
    weekly: { border: 'var(--block-weekly)', bg: 'var(--block-weekly-soft)' },
    date_schedule: { border: 'var(--block-date)', bg: 'var(--block-date-soft)' },
  }
  return colorMap[kind] ?? colorMap.single
}

const heldOverlayStyle = computed(() => {
  const d = heldDrag.value
  if (!d) return {}
  const theme = heldCardTheme(d.payload.kind)
  if (d.phase === 'snapping' && d.snapRect) {
    return {
      width: `${d.snapRect.width}px`,
      height: `${d.snapRect.height}px`,
      transform: `translate3d(${d.snapRect.left}px, ${d.snapRect.top}px, 0) scale(1) rotate(0deg)`,
      borderColor: theme.border,
      background: theme.bg,
    }
  }
  if (d.phase === 'returning') {
    return {
      width: `${d.sourceRect.width}px`,
      height: `${d.sourceRect.height}px`,
      transform: `translate3d(${d.sourceRect.left}px, ${d.sourceRect.top}px, 0) scale(1) rotate(0deg)`,
      borderColor: theme.border,
      background: theme.bg,
    }
  }
  return {
    width: `${d.width}px`,
    height: `${d.height}px`,
    transform: `translate3d(${d.x}px, ${d.y}px, 0) scale(1.045) rotate(-1.2deg)`,
    borderColor: d.statusBadge === 'forbidden' ? 'var(--danger)' : theme.border,
    background: theme.bg,
  }
})

function pickUpCard(ev: PickUpEvent, payload: Omit<DragPayload, 'cardKey'>, cardKey: string) {
  if (heldDrag.value) clearAllDragState()
  // A slot is a short row at rest, but uses standard card proportions in hand.
  const slot = isSlotSource(payload.source)
  const editor = payload.source === 'editor'
  const width = editor ? 132 : slot ? Math.max(152, Math.min(208, ev.sourceRect.width)) : ev.sourceRect.width
  const height = editor ? 66 : slot ? 62 : ev.sourceRect.height
  const offsetX = editor ? width / 2 : slot ? ev.offsetX * width / ev.sourceRect.width : ev.offsetX
  const offsetY = editor ? height / 2 : slot ? ev.offsetY * height / ev.sourceRect.height : ev.offsetY
  heldDrag.value = {
    payload: { ...payload, cardKey },
    timeLabel: ev.timeLabel,
    x: ev.clientX - offsetX,
    y: ev.clientY - offsetY,
    offsetX,
    offsetY,
    width,
    height,
    sourceRect: ev.sourceRect,
    phase: 'holding',
    hoverZone: '',
    hoverEntryId: '',
    hoverInsertIndex: -1,
    statusBadge: '',
    statusText: '',
  }
  document.body.style.userSelect = 'none'
  document.body.style.cursor = 'grabbing'
  window.addEventListener('scroll', onHeldScroll, true)
  window.addEventListener('pointermove', onHeldPointerMove, { passive: false })
  window.addEventListener('pointerup', onHeldPointerUp)
  window.addEventListener('pointercancel', onHeldPointerCancel)
  window.addEventListener('keydown', onHeldKeyDown)
  window.addEventListener('blur', onHeldPointerCancel)
  evaluateDropHit(ev.clientX, ev.clientY)
  if (editor && !window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
    // Animate an offset independent of the pointer-following transform.
    const source = ev.sourceRect
    void nextTick(() => {
      if (heldDrag.value?.payload.id !== payload.id || heldDrag.value.phase !== 'holding') return
      shrinkAnimation = heldCardEl.value?.animate([
        {
          width: `${source.width}px`, height: `${source.height}px`, opacity: 0.45,
          translate: `${source.left - ev.clientX + offsetX}px ${source.top - ev.clientY + offsetY}px`,
        },
        { width: `${width}px`, height: `${height}px`, opacity: 1, translate: '0px 0px' },
      ], { duration: 240, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' })
    })
  }
}

function onHeldKeyDown(e: KeyboardEvent) {
  if (e.key === 'Escape') onHeldPointerCancel()
}

function onHeldScroll() {
  const d = heldDrag.value
  if (d) evaluateDropHit(d.x + d.offsetX, d.y + d.offsetY)
}

function onHeldPointerMove(e: PointerEvent) {
  const d = heldDrag.value
  if (!d || d.phase !== 'holding') return
  e.preventDefault()
  d.x = e.clientX - d.offsetX
  d.y = e.clientY - d.offsetY
  evaluateDropHit(e.clientX, e.clientY)
}

let pendingEntryDrag: {
  pointerId: number
  startX: number
  startY: number
  rect: DOMRect
  payload: Omit<DragPayload, 'cardKey'> | EditorKind
  cardKey: string
  timeLabel: string
} | null = null

function startEntryPointerDrag(
  e: PointerEvent,
  payload: Omit<DragPayload, 'cardKey'> | EditorKind,
  cardKey: string,
  timeLabel = '',
) {
  if (e.button !== 0 || !e.isPrimary || trimDrag.value) return
  const editor = typeof payload === 'string'
  if (!editor && e.target instanceof Element && e.target.closest('button, input, select, textarea, a, .ez-no-drag')) return
  const handle = e.currentTarget as HTMLElement
  const el = editor ? handle.closest<HTMLElement>('[data-drop-zone]') : handle
  if (!el) return
  cancelPendingEntryDrag()
  pendingEntryDrag = {
    pointerId: e.pointerId,
    startX: e.clientX,
    startY: e.clientY,
    rect: el.getBoundingClientRect(),
    payload,
    cardKey,
    timeLabel,
  }
  window.addEventListener('pointermove', onPendingEntryMove, { passive: false })
  window.addEventListener('pointerup', cancelPendingEntryDrag)
  window.addEventListener('pointercancel', cancelPendingEntryDrag)
  window.addEventListener('blur', cancelPendingEntryDrag)
}

function onPendingEntryMove(e: PointerEvent) {
  if (!pendingEntryDrag || e.pointerId !== pendingEntryDrag.pointerId) return
  const pending = pendingEntryDrag.payload
  const threshold = typeof pending !== 'string' && pending.source === 'date-board' ? 4 : 3
  if (Math.hypot(e.clientX - pendingEntryDrag.startX, e.clientY - pendingEntryDrag.startY) < threshold) return
  e.preventDefault()
  const p = pendingEntryDrag
  cancelPendingEntryDrag()
  const payload = typeof pending === 'string' ? captureEditor(pending) : pending
  if (!payload) return
  const snapshot = payload.snapshot
  const offsetX = Math.max(12, Math.min(p.rect.width - 12, p.startX - p.rect.left))
  const offsetY = Math.max(12, Math.min(p.rect.height - 12, p.startY - p.rect.top))
  pickUpCard(
    {
      clientX: e.clientX,
      clientY: e.clientY,
      offsetX,
      offsetY,
      sourceRect: { left: p.rect.left, top: p.rect.top, width: p.rect.width, height: p.rect.height },
      timeLabel: snapshot && 'entries' in snapshot
        ? `${snapshot.entries.length} ${snapshot.kind === 'daily' ? '个时段' : '天排程'}`
        : payload.localTime || p.timeLabel,
    },
    payload,
    p.cardKey,
  )
}

function cancelPendingEntryDrag() {
  pendingEntryDrag = null
  window.removeEventListener('pointermove', onPendingEntryMove)
  window.removeEventListener('pointerup', cancelPendingEntryDrag)
  window.removeEventListener('pointercancel', cancelPendingEntryDrag)
  window.removeEventListener('blur', cancelPendingEntryDrag)
}

function computeInsertIndex(zoneName: string, clientX: number, clientY: number): number {
  const container = document.querySelector(`[data-drop-zone="${zoneName}"]`)
  if (!container) return 0
  const items = Array.from(container.querySelectorAll<HTMLElement>('[data-reorder-item]'))
  if (items.length === 0) return 0
  for (let i = 0; i < items.length; i++) {
    const r = items[i].getBoundingClientRect()
    const midX = r.left + r.width / 2
    // Same row or above this row, and left of midpoint -> insert before index i
    if (clientY < r.top) return i
    if (clientY <= r.bottom + 12 && clientX < midX) return i
  }
  return items.length
}

function pressBoardEntry(ev: PointerEvent, entry: DateScheduleEntry, name: string) {
  if (!entry.kind) return
  const label = entry.kind === 'weekly'
    ? `${entry.date?.slice(5)} ~ ${entry.endDate?.slice(5)}`
    : entry.localTime || entry.date?.slice(5) || ''
  let override = cloneOverride(entry.override)
  const draftOverride = override as (PlanEntryOverride & { removedTemplateSlots?: string[] }) | undefined
  if (draftOverride?.removedTemplateSlots?.length) {
    draftOverride.removedSlotIds = [...new Set([...(draftOverride.removedSlotIds ?? []), ...draftOverride.removedTemplateSlots])]
    delete draftOverride.removedTemplateSlots
  }
  let templateId =
    entry.kind === 'single' ? entry.taskId : entry.kind === 'daily' ? entry.dailyPlanId : entry.weeklyPlanId
  let snapshot: Plan | undefined
  let weeklyTransferMeta: DragPayload['weeklyTransferMeta']
  if (entry.kind === 'weekly') {
    const extracted = dateSectionRef.value?.extractWeeklyPlanEntries(entry.id)
    if (extracted) {
      weeklyTransferMeta = {
        activeDays: extracted.activeDays,
        hasWeekdayTimeConflict: extracted.hasWeekdayTimeConflict,
        empty: extracted.entries.length === 0,
      }
      if (extracted.modified || !templateId) {
        const snapId = `eph-${newDraftId()}`
        snapshot = {
          id: snapId,
          name,
          kind: 'weekly',
          ephemeral: true,
          revision: 0,
          updatedAt: Date.now(),
          entries: extracted.entries,
        }
        templateId = snapId
      }
    }
  }
  startEntryPointerDrag(ev, {
    source: 'date-board',
    kind: entry.kind,
    id: entry.id,
    templateId,
    name,
    localTime: entry.localTime,
    override,
    snapshot,
    weeklyTransferMeta,
  }, `date-board:${entry.id}`, label)
}

function pressSlot(
  source: SlotSource,
  ev: PointerEvent,
  slot: { id: string; taskId?: string; time: string },
  meta: { originEntryId: string; originDate?: string },
  removeSlot?: () => void,
) {
  if (!slot.taskId) return
  const cardKey = meta.originDate
    ? `${source}:${meta.originEntryId}:${meta.originDate}:${slot.id}`
    : `${source}:${meta.originEntryId}:${slot.id}`
  startEntryPointerDrag(ev, {
    source,
    kind: 'single',
    id: slot.taskId,
    name: taskNameById(slot.taskId),
    localTime: slot.time,
    originEntryId: meta.originEntryId,
    originDate: meta.originDate,
    originSlotId: slot.id,
    removeSlot,
  }, cardKey, slot.time)
}

function pressDateSlot(
  ev: PointerEvent,
  payload: { entryId: string; date: string; slot: { id: string; taskId: string; time: string } },
  remove?: () => void,
) {
  pressSlot('date-slot-sub', ev, payload.slot, { originEntryId: payload.entryId, originDate: payload.date }, remove)
}

function pressWeeklyDay(ev: PointerEvent, payload: WeeklyDayDragPayload, remove: () => void) {
  startEntryPointerDrag(ev, {
    source: 'date-weekly-day',
    kind: payload.kind,
    id: payload.templateId,
    templateId: payload.templateId,
    name: payload.name,
    localTime: payload.localTime,
    override: cloneOverride(payload.override),
    snapshot: payload.snapshot,
    originEntryId: payload.entryId,
    originDate: payload.date,
    removeSlot: remove,
  }, `date-weekly-day:${payload.entryId}:${payload.date}`, payload.timeLabel)
}

function pickUpTempDateSchedule(payload: { ev: PickUpEvent; instance: DateScheduleInstance }) {
  const { ev, instance } = payload
  pickUpCard(
    ev,
    {
      source: 'date-temp',
      kind: 'date_schedule',
      id: instance.id,
      name: instance.name,
      startDate: instance.startDate,
      endDate: instance.endDate,
    },
    `date-temp:${instance.id}`,
  )
}

function evaluateDropHit(clientX: number, clientY: number) {
  const d = heldDrag.value
  if (!d || d.phase !== 'holding') return
  const els = document.elementsFromPoint(clientX, clientY)

  // elementsFromPoint is in paint order. Stop at the first target OR the
  // surface of its layer, including blank library, handle and sheet space.
  const edge = edgeAt(clientX, clientY)
  const layer = els[0]?.closest('[data-drop-layer]')
  // Dwelling on the sheet handle toggles between 日/周排程 and 日期排班 without releasing the held card.
  const fromDateSheet = d.payload.source === 'date-board' || d.payload.source === 'date-slot-sub' || d.payload.source === 'date-weekly-day'
  const canRaise = !sheetRaised.value && !fromDateSheet && d.payload.source !== 'date-temp'
  const canLower = sheetRaised.value && fromDateSheet
  if (!edge && layer === handleEl.value && (canRaise || canLower)) {
    sheetHoverTimer ??= setTimeout(() => {
      sheetHoverTimer = undefined
      if (canRaise && !sheetRaised.value) toggleSheet()
      else if (canLower && sheetRaised.value) toggleSheet()
    }, 350)
  } else {
    clearTimeout(sheetHoverTimer)
    sheetHoverTimer = undefined
  }
  let target: HTMLElement | undefined
  for (const el of els) {
    if (!layer || el === layer || !layer.contains(el)) break
    if (!(el instanceof HTMLElement)) continue
    const data = el.dataset
    if (data.dropZone || data.dateEntryId || data.dateSlot || data.weeklyEntryId) {
      target = el
      break
    }
  }
  // Reordering an entry uses only its own enclosing composer.
  const zone = (target?.closest<HTMLElement>('[data-drop-zone]')?.dataset.dropZone ?? '') as HeldDragState['hoverZone']
  if (zone === 'library-trash' || edge) {
    clearWeeklyEntryHover()
    dateSectionRef.value?.clearBoardHover()
    d.hoverEntryId = ''
    d.hoverInsertIndex = -1
    if (zone === 'library-trash') {
      const allowed = d.payload.source === 'library'
      d.hoverZone = zone
      d.statusBadge = allowed ? 'ok' : 'forbidden'
      d.statusText = allowed ? '松手永久删除该模板' : '仅可删除「可用任务」中的模板'
    } else {
      const hint = edgeHint(d.payload)
      d.hoverZone = edge
      d.statusBadge = hint ? '' : 'ok'
      d.statusText = hint || '松手移出该任务'
    }
    return
  }
  if (!target?.dataset.weeklyEntryId) clearWeeklyEntryHover()

  if (d.payload.source === 'date-temp') {
    if (zone === 'sequence') {
      d.hoverZone = 'sequence'
      d.hoverEntryId = ''
      if (applyingSequence.value) {
        d.hoverInsertIndex = -1
        d.statusBadge = 'forbidden'
        d.statusText = '序列正在保存中，请稍候'
      } else if (draftSequenceBlocks.value.length >= maxSeqBlocks.value) {
        d.hoverInsertIndex = -1
        d.statusBadge = 'forbidden'
        d.statusText = `已达上限 ${maxSeqBlocks.value} 块`
      } else {
        d.hoverInsertIndex = computeInsertIndex('sequence', clientX, clientY)
        d.statusBadge = 'ok'
        d.statusText = '松手立即激活该一次性日期排班'
      }
    } else {
      d.hoverZone = ''
      d.hoverEntryId = ''
      d.hoverInsertIndex = -1
      d.statusBadge = 'forbidden'
      d.statusText = '仅能一次性拖入左上角生效任务序列'
    }
    return
  }

  const canInsert =
    d.payload.source === 'library' ||
    d.payload.source === 'editor' ||
    d.payload.source === 'daily-composer' ||
    d.payload.source === 'weekly-composer' ||
    (d.payload.source === 'sequence' && d.payload.kind !== 'date_schedule') ||
    (d.payload.source === 'date-board' && Boolean(d.payload.templateId)) ||
    isSlotSource(d.payload.source)
  if ((canInsert || d.payload.source === 'date-board') &&
      target && (target.dataset.dateEntryId || target.dataset.dateSlot) && dateSectionRef.value) {
    const check = dateSectionRef.value.evaluateBoardDrop(target, d.payload, clientX, clientY)
    d.hoverZone = 'date-board'
    d.hoverEntryId = ''
    d.hoverInsertIndex = -1
    d.statusBadge = check.ok ? 'ok' : 'forbidden'
    d.statusText = check.text
    return
  }
  dateSectionRef.value?.clearBoardHover()
  // Multi-day calendar weekly bars may only move within the date board; single/daily instances carry templateId + override.
  if (d.payload.source === 'date-board' && !d.payload.templateId) {
    d.hoverZone = ''
    d.statusBadge = ''
    d.statusText = ''
    return
  }
  if (canInsert && target) {
    const { weeklyEntryId } = target.dataset
    if (weeklyEntryId && !(d.payload.source === 'weekly-composer' && d.payload.placedId === weeklyEntryId)) {
      const entryId = weeklyEntryId
      const entry = weeklyEntries.value.find((x) => x.id === entryId)
      if (entry) {
        d.hoverZone = 'weekly-entry'
        d.hoverEntryId = entryId
        d.hoverInsertIndex = -1
        const dragIsDailyFormat = d.payload.kind === 'daily' || Boolean(d.payload.override?.compositeTasks?.length)
        if (dragIsDailyFormat && isDailyFormattedEntry(entry)) {
          forbiddenTargetId.value = entry.id
          hoverInsertTargetId.value = ''
          d.statusBadge = 'forbidden'
          d.statusText = entry.dailyPlanId ? '日格式块不可互相插入' : '已转为日任务格式，不可再插入日格式块'
          return
        }
        if (d.payload.kind === 'single') {
          if (d.payload.source === 'weekly-slot' && d.payload.originEntryId === entry.id) {
            forbiddenTargetId.value = ''
            hoverInsertTargetId.value = ''
            d.statusBadge = ''
            d.statusText = '松手返回原位'
            return
          }
          forbiddenTargetId.value = ''
          if (hoverInsertTargetId.value !== entry.id) {
            hoverInsertTargetId.value = entry.id
            if (hoverExpandTimer) clearTimeout(hoverExpandTimer)
            hoverExpandTimer = setTimeout(() => {
              expandedDailyEntryId.value = entry.id
            }, 180)
          }
          const isMove =
            isSlotSource(d.payload.source) ||
            d.payload.source === 'daily-composer' ||
            d.payload.source === 'weekly-composer' ||
            d.payload.source === 'date-board'
          d.statusBadge = 'ok'
          d.statusText = entry.dailyPlanId
            ? isMove ? '松手移入日任务（混色块）' : '松手插入日任务（混色块）'
            : isDailyFormattedEntry(entry)
              ? isMove ? '松手移入单次日格式块' : '松手继续插入单次日格式块'
              : isMove ? '松手移入合体为日格式单次块' : '松手合体为日格式单次块'
          return
        }
      }
    }
  }
  if (target?.dataset.weeklyEntryId) clearWeeklyEntryHover()

  d.hoverZone = zone
  d.hoverEntryId = ''

  if (zone === 'sequence') {
    if (d.payload.source === 'sequence') {
      d.hoverInsertIndex = computeInsertIndex('sequence', clientX, clientY)
      d.statusBadge = 'ok'
      d.statusText = '松手调整序列顺序'
    } else if (d.payload.weeklyTransferMeta?.empty) {
      d.hoverInsertIndex = -1
      d.statusBadge = 'forbidden'
      d.statusText = '该周排班当前没有可执行时段'
    } else if (d.payload.weeklyTransferMeta?.hasWeekdayTimeConflict) {
      d.hoverInsertIndex = -1
      d.statusBadge = 'forbidden'
      d.statusText = '跨多周含重复星期时间冲突，请用右下角「应用」部署'
    } else if (draftSequenceBlocks.value.length >= maxSeqBlocks.value) {
      d.hoverInsertIndex = -1
      d.statusBadge = 'forbidden'
      d.statusText = `已达上限 ${maxSeqBlocks.value} 块`
    } else {
      d.hoverInsertIndex = computeInsertIndex('sequence', clientX, clientY)
      d.statusBadge = 'ok'
      d.statusText = '松手吸附至生效序列'
    }
    return
  }
  if (zone === 'single-editor') {
    d.hoverInsertIndex = -1
    if (d.payload.kind === 'single') {
      d.statusBadge = 'ok'
      d.statusText = '松手载入单次任务设置编辑'
    } else {
      d.statusBadge = 'forbidden'
      d.statusText = '此处仅载入单次任务'
    }
    return
  }
  if (zone === 'daily-composer') {
    if (d.payload.source === 'daily-composer') {
      d.hoverInsertIndex = computeInsertIndex('daily-composer', clientX, clientY)
      d.statusBadge = 'ok'
      d.statusText = '松手调整日排程顺序'
    } else if (d.payload.kind === 'single') {
      d.hoverInsertIndex = computeInsertIndex('daily-composer', clientX, clientY)
      d.statusBadge = 'ok'
      const cmpCnt = d.payload.override?.compositeTasks?.length ?? 0
      if (cmpCnt > 0) {
        d.statusText = `松手移入 ${1 + cmpCnt} 个时段至日任务排程`
      } else {
        d.statusText = isSlotSource(d.payload.source) || d.payload.source === 'weekly-composer' ? '松手移至日任务排程' : '松手吸附至日任务排程'
      }
    } else if (d.payload.kind === 'daily') {
      d.hoverInsertIndex = -1
      d.statusBadge = 'ok'
      d.statusText = d.payload.source === 'date-weekly-day' || d.payload.source === 'date-board' ? '松手移入该日任务编辑' : '松手载入该日任务编辑'
    } else {
      d.hoverInsertIndex = -1
      d.statusBadge = 'forbidden'
      d.statusText = '日排程仅接受单次/日任务'
    }
    return
  }
  if (zone === 'weekly-composer') {
    if (d.payload.source === 'weekly-composer') {
      d.hoverInsertIndex = computeInsertIndex('weekly-composer', clientX, clientY)
      d.statusBadge = 'ok'
      d.statusText = '松手调整周排程顺序'
    } else if (d.payload.kind === 'daily' || d.payload.kind === 'single') {
      d.hoverInsertIndex = computeInsertIndex('weekly-composer', clientX, clientY)
      d.statusBadge = 'ok'
      d.statusText = isSlotSource(d.payload.source) || d.payload.source === 'daily-composer' ? '松手移至周任务排程' : '松手吸附至周任务排程'
    } else if (d.payload.kind === 'weekly') {
      d.hoverInsertIndex = -1
      if (d.payload.weeklyTransferMeta?.empty) {
        d.statusBadge = 'forbidden'
        d.statusText = '该周排班当前没有可执行时段'
      } else {
        d.statusBadge = 'ok'
        d.statusText = d.payload.source === 'date-board' ? '松手移入周任务排程编辑' : '松手载入该周任务编辑'
      }
    } else {
      d.hoverInsertIndex = -1
      d.statusBadge = 'forbidden'
      d.statusText = '不支持该类型'
    }
    return
  }

  d.hoverInsertIndex = -1
  d.statusBadge = ''
  d.statusText = ''
}

function triggerReturnAnimation() {
  const d = heldDrag.value
  if (!d) return
  d.phase = 'returning'
  d.statusBadge = ''
  d.statusText = ''
  animFinishTimer = setTimeout(() => {
    heldDrag.value = null
  }, 245)
}

async function triggerMagneticSnap(targetId: string, fallbackZoneSelector?: string) {
  const d = heldDrag.value
  if (!d) return
  if (targetId) {
    if (d.payload.snapshot) {
      rememberSnapshot(d.payload.snapshot)
      if (d.hoverZone === 'weekly-composer') sortWeeklyEntries()
      if (d.hoverZone === 'daily-composer') dailyConflictHint.value = validateDailyTimes()
    }
    landingItemId.value = targetId
  }
  await nextTick()

  let targetRect: DOMRect | null = null
  if (targetId) {
    const el = document.querySelector(`[data-landing-id="${CSS.escape(targetId)}"]`)
    if (el) targetRect = el.getBoundingClientRect()
  }
  if (!targetRect && fallbackZoneSelector) {
    const el = document.querySelector(fallbackZoneSelector)
    if (el) {
      const r = el.getBoundingClientRect()
      targetRect = new DOMRect(r.left + 16, r.top + 48, Math.min(d.width, r.width - 32), d.height)
    }
  }
  if (!targetRect) {
    landingItemId.value = ''
    heldDrag.value = null
    return
  }

  // Trigger smooth GPU spring flight into exact target slot
  d.statusBadge = ''
  d.statusText = ''
  d.snapRect = {
    left: targetRect.left,
    top: targetRect.top,
    width: targetRect.width,
    height: targetRect.height,
  }
  // Ensure transition class applies on next animation frame
  requestAnimationFrame(() => {
    if (heldDrag.value === d) d.phase = 'snapping'
  })

  animFinishTimer = setTimeout(() => {
    const landed = targetId
    landingItemId.value = ''
    heldDrag.value = null
    if (landed) {
      settledItemId.value = landed
      settleTimer = setTimeout(() => {
        if (settledItemId.value === landed) settledItemId.value = ''
      }, 360)
    }
  }, 285)
}

function removeMovedOrigin(drag: DragPayload) {
  if (isSlotSource(drag.source)) {
    drag.removeSlot?.()
    return
  }
  if (drag.source === 'daily-composer' && drag.placedId) {
    const idx = dailyEntries.value.findIndex((item) => item.id === drag.placedId)
    if (idx >= 0) {
      dailyEntries.value.splice(idx, 1)
      dailyEntries.value.forEach((item, i) => (item.position = i))
      dailyConflictHint.value = validateDailyTimes()
    }
    return
  }
  if (drag.source === 'weekly-composer' && drag.placedId) {
    const idx = weeklyEntries.value.findIndex((item) => item.id === drag.placedId)
    if (idx >= 0) {
      weeklyEntries.value.splice(idx, 1)
      weeklyEntries.value.forEach((item, i) => (item.position = i))
      if (expandedDailyEntryId.value === drag.placedId) expandedDailyEntryId.value = ''
      weeklyConflictHint.value = ''
    }
    return
  }
  if (drag.source === 'date-board') {
    dateSectionRef.value?.deleteEntry(drag.id)
  }
}

function dropAtEdge(drag: DragPayload) {
  const hint = edgeHint(drag)
  if (hint) {
    if (isSlotSource(drag.source)) showToast(hint, 'info')
    triggerReturnAnimation()
    return
  }
  switch (drag.source) {
    case 'sequence':
      if (drag.placedId) removeSequenceBlock(drag.placedId)
      break
    case 'daily-composer':
    case 'weekly-composer': {
      const daily = drag.source === 'daily-composer'
      const list = daily ? dailyEntries.value : weeklyEntries.value
      const index = list.findIndex((item) => item.id === drag.placedId)
      if (index < 0) break
      list.splice(index, 1)
      list.forEach((item, i) => (item.position = i))
      if (daily) dailyConflictHint.value = validateDailyTimes()
      else {
        if (expandedDailyEntryId.value === drag.placedId) expandedDailyEntryId.value = ''
        weeklyConflictHint.value = ''
      }
      break
    }
    case 'date-board':
      dateSectionRef.value?.deleteEntry(drag.id)
      break
    case 'weekly-slot':
    case 'date-slot-sub':
    case 'date-weekly-day':
      drag.removeSlot?.()
      break
  }
  clearAllDragState()
}

async function onHeldPointerUp(e: PointerEvent) {
  // Scrolling can move a different surface under a stationary pointer.
  evaluateDropHit(e.clientX, e.clientY)
  detachDragListeners()
  const d = heldDrag.value
  if (!d || d.phase !== 'holding') return
  const drag = d.payload
  const zone = d.hoverZone
  const entryId = d.hoverEntryId
  const insertAt = d.hoverInsertIndex
  clearWeeklyEntryHover()

  // Returning a grip to its own editor preserves the draft and its edit target.
  if (drag.source === 'editor' && (d.statusBadge !== 'ok' ||
    (zone === 'single-editor' && drag.kind === 'single') ||
    (zone === 'daily-composer' && drag.kind === 'daily') ||
    (zone === 'weekly-composer' && drag.kind === 'weekly'))) {
    dateSectionRef.value?.clearBoardHover()
    triggerReturnAnimation()
    return
  }

  if (zone === 'library-trash') {
    if (drag.source === 'library') {
      clearAllDragState()
      requestTemplateDelete(drag.kind, drag.id, drag.name)
    } else triggerReturnAnimation()
    return
  }
  if (zone === 'edge-left') {
    dropAtEdge(drag)
    return
  }

  if (zone === 'date-board') {
    if (drag.snapshot) rememberSnapshot(drag.snapshot)
    const landing = dateSectionRef.value?.handleBoardDrop(drag)
    if (landing) {
      if (drag.source === 'daily-composer' || drag.source === 'weekly-composer') {
        removeMovedOrigin(drag)
      }
      await triggerMagneticSnap(landing)
    } else triggerReturnAnimation()
    return
  }

  if (zone === 'sequence') {
    if (applyingSequence.value || drag.weeklyTransferMeta?.empty || drag.weeklyTransferMeta?.hasWeekdayTimeConflict) {
      triggerReturnAnimation()
      return
    }
    if (drag.snapshot) rememberSnapshot(drag.snapshot)
    const prevDirty = sequenceDirty.value
    const newId = applyDropToSequence(drag, insertAt)
    if (newId) {
      await triggerMagneticSnap(newId, '[data-drop-zone="sequence"]')
      // Per spec: dropping temporary one-time date schedule into Active Sequence immediately activates & refreshes!
      // Only consume the temporary block AFTER backend persistence succeeds!
      if (drag.source === 'date-temp') {
        const ok = await applySequence(false)
        if (ok) {
          dateSectionRef.value?.consumeTempBlock(drag.id)
        } else {
          // Revert unapplied temp block from draft so the temporary card stays intact for retry.
          draftSequenceBlocks.value = draftSequenceBlocks.value
            .filter((b) => b.id !== newId)
            .map((b, i) => ({ ...b, position: i }))
          sequenceDirty.value = prevDirty
        }
      }
      return
    }
    triggerReturnAnimation()
    return
  }

  if (zone === 'single-editor') {
    if (drag.kind === 'single') {
      loadSingleTaskIntoEditor(drag.templateId || drag.id, drag.localTime)
      await triggerMagneticSnap('', '[data-drop-zone="single-editor"]')
      return
    }
    triggerReturnAnimation()
    return
  }

  if (zone === 'daily-composer') {
    if (drag.snapshot) rememberSnapshot(drag.snapshot)
    const res = applyDropToDailyComposer(drag, insertAt)
    if (res.accepted) {
      if (drag.source !== 'daily-composer' && drag.source !== 'library' && drag.source !== 'editor') {
        removeMovedOrigin(drag)
      }
      await triggerMagneticSnap(res.landingId, '[data-drop-zone="daily-composer"]')
      return
    }
    triggerReturnAnimation()
    return
  }

  if (zone === 'weekly-entry' && entryId) {
    const entry = weeklyEntries.value.find((x) => x.id === entryId)
    if (entry && applyDropIntoWeeklyEntry(drag, entry)) {
      if (drag.source !== 'library' && drag.source !== 'editor') {
        removeMovedOrigin(drag)
      }
      await triggerMagneticSnap(entry.id, '[data-drop-zone="weekly-composer"]')
      return
    }
    triggerReturnAnimation()
    return
  }

  if (zone === 'weekly-composer') {
    if (drag.weeklyTransferMeta?.empty) {
      triggerReturnAnimation()
      return
    }
    if (drag.snapshot) rememberSnapshot(drag.snapshot)
    const res = applyDropToWeeklyComposer(drag, insertAt)
    if (res.accepted) {
      if (drag.weeklyTransferMeta?.hasWeekdayTimeConflict) {
        weeklyConflictHint.value = `跨 ${drag.weeklyTransferMeta.activeDays} 天排班存在相同星期重复时段，请在周任务排程中微调后再保存`
      }
      if (drag.source !== 'weekly-composer' && drag.source !== 'library' && drag.source !== 'editor') {
        removeMovedOrigin(drag)
      }
      await triggerMagneticSnap(res.landingId, '[data-drop-zone="weekly-composer"]')
      return
    }
    triggerReturnAnimation()
    return
  }

  triggerReturnAnimation()
}

function onHeldPointerCancel() {
  detachDragListeners()
  dateSectionRef.value?.clearBoardHover()
  clearWeeklyEntryHover()
  triggerReturnAnimation()
}

function applyDropToSequence(drag: DragPayload, insertAt: number): string {
  // Reordering within Active Sequence!
  if (drag.source === 'sequence' && drag.index !== undefined) {
    const from = drag.index
    if (from < 0 || from >= draftSequenceBlocks.value.length) return ''
    const [moved] = draftSequenceBlocks.value.splice(from, 1)
    let to = insertAt >= 0 ? insertAt : draftSequenceBlocks.value.length
    if (to > from) to -= 1
    to = Math.max(0, Math.min(draftSequenceBlocks.value.length, to))
    draftSequenceBlocks.value.splice(to, 0, moved)
    draftSequenceBlocks.value.forEach((b, i) => (b.position = i))
    if (to !== from) sequenceDirty.value = true
    return moved.id
  }

  if (draftSequenceBlocks.value.length >= maxSeqBlocks.value) {
    showToast(`生效任务序列最多容纳 ${maxSeqBlocks.value} 个块（可在设置中调整上限）`, 'error')
    return ''
  }
  const id = `seq-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 5)}`
  const refId = drag.templateId || drag.id
  const override = cloneOverride(drag.override)
  const newBlock: SequenceBlock = {
    id,
    position: 0,
    kind: drag.kind,
    refId,
    name: drag.name,
    repeatMode: drag.kind === 'date_schedule' ? 'once_remove' : draftSequenceRepeatMode.value,
    startDate: drag.startDate,
    endDate: drag.endDate,
    localTime: drag.kind === 'single' ? drag.localTime || '00:00' : '',
    status: 'pending',
    override,
    colorRatio: drag.kind === 'daily' ? computeDailyBlockHybridRatio(refId, override) : 0,
  }
  const idx = insertAt >= 0 ? Math.min(draftSequenceBlocks.value.length, insertAt) : draftSequenceBlocks.value.length
  draftSequenceBlocks.value.splice(idx, 0, newBlock)
  draftSequenceBlocks.value.forEach((b, i) => (b.position = i))
  sequenceDirty.value = true
  return id
}

function updateSequenceRepeatMode(mode: RepeatMode) {
  if (draftSequenceRepeatMode.value === mode) return
  draftSequenceRepeatMode.value = mode
  draftSequenceBlocks.value.forEach((b) => {
    if (b.kind !== 'date_schedule') b.repeatMode = mode
  })
  sequenceDirty.value = true
}

function updateSequenceBlockTime(blockId: string, time: string) {
  const b = draftSequenceBlocks.value.find((x) => x.id === blockId)
  if (b) {
    b.localTime = time
    sequenceDirty.value = true
  }
}

function sequenceDailyEditableSlots(blk: SequenceBlock): EditableSlotItem[] | undefined {
  if (blk.kind === 'single' && blk.override?.compositeTasks?.length) {
    const baseDefault = taskById(blk.refId)?.defaultLocalTime || '00:00'
    const baseTime = blk.localTime || '08:00'
    return [
      {
        id: '__single_base__',
        time: baseTime,
        label: taskNameById(blk.refId),
        overridden: baseTime !== baseDefault,
        tone: 'single' as const,
      },
      ...blk.override.compositeTasks.map((c) => ({
        id: c.id,
        time: c.localTime,
        label: taskNameById(c.taskId),
        overridden: c.localTime !== (taskById(c.taskId)?.defaultLocalTime || '00:00'),
        tone: 'single' as const,
      })),
    ].sort((a, b) => a.time.localeCompare(b.time))
  }
  if (blk.kind !== 'daily') return undefined
  const dp = dailyPlanById(blk.refId)
  if (!dp) return undefined
  const overrides = blk.override?.timeOverrides ?? {}
  const removed = blk.override?.removedSlotIds ?? []
  return [
    ...dp.entries
      .filter((e) => !removed.includes(e.id))
      .map((e) => ({
        id: e.id,
        time: overrides[e.id] || e.localTime || '00:00',
        label: taskNameById(e.taskId),
        overridden: Boolean(overrides[e.id] && overrides[e.id] !== (e.localTime || '00:00')),
        tone: 'daily' as const,
      })),
    ...(blk.override?.insertedTasks?.map((ins) => ({
      id: ins.id,
      time: ins.localTime,
      label: taskNameById(ins.taskId),
      overridden: true,
      tone: 'single' as const,
    })) ?? []),
  ].sort((a, b) => a.time.localeCompare(b.time))
}

function updateSequenceBlockSlotTime(blockId: string, slotId: string, time: string) {
  const b = draftSequenceBlocks.value.find((x) => x.id === blockId)
  if (!b) return
  if (slotId === '__single_base__') {
    b.localTime = time
    sequenceDirty.value = true
    return
  }
  const cmp = b.override?.compositeTasks?.find((x) => x.id === slotId)
  if (cmp) {
    cmp.localTime = time
    sequenceDirty.value = true
    return
  }
  const ins = b.override?.insertedTasks?.find((x) => x.id === slotId)
  if (ins) {
    ins.localTime = time
    sequenceDirty.value = true
    return
  }
  if (!b.override) b.override = {}
  if (!b.override.timeOverrides) b.override.timeOverrides = {}
  b.override.timeOverrides[slotId] = time
  sequenceDirty.value = true
}

function removeSequenceBlock(blockId: string) {
  draftSequenceBlocks.value = draftSequenceBlocks.value
    .filter((b) => b.id !== blockId)
    .map((b, i) => ({ ...b, position: i }))
  sequenceDirty.value = true
}

async function applySequence(forceOverwrite = false): Promise<boolean> {
  if (!sequenceDirty.value || applyingSequence.value) return false
  applyingSequence.value = true
  try {
    const currentSeq = appState.sequencePreview?.sequence
    const expectedRev = forceOverwrite
      ? (currentSeq?.revision ?? draftBaseRevision.value)
      : draftBaseRevision.value
    const payload: ActiveSequence = {
      revision: expectedRev,
      timezone: currentSeq?.timezone || appState.settings?.settings.timezone || 'Asia/Shanghai',
      repeatMode: draftSequenceRepeatMode.value,
      maxBlocks: maxSeqBlocks.value,
      lastExpandedAt: currentSeq?.lastExpandedAt ?? 0,
      updatedAt: Date.now(),
      blocks: draftSequenceBlocks.value.map((b, i) => ({
        ...b,
        position: i,
        repeatMode: b.kind === 'date_schedule' ? 'once_remove' : draftSequenceRepeatMode.value,
      })),
    }
    payload.blocks = await materializeSnapshots(payload.blocks)
    const res = await api.saveSequence(payload, expectedRev)
    await refreshTasksAndPlans()
    appState.sequencePreview = {
      ...res,
      sequence: { ...res.sequence, blocks: res.sequence?.blocks ?? [] },
      timeline: res.timeline ?? [],
      warnings: res.warnings ?? [],
    }
    draftSequenceBlocks.value = JSON.parse(JSON.stringify(res.sequence?.blocks ?? [])) as SequenceBlock[]
    draftSequenceRepeatMode.value = res.sequence.repeatMode || draftSequenceRepeatMode.value
    draftBaseRevision.value = res.sequence.revision
    sequenceDirty.value = false
    sequenceConflict.value = false
    librarySingleTimeOverrides.value = {}
    await refreshOverview()
    showToast('生效任务序列已激活并同步至左侧边栏', 'success')
    return true
  } catch (err) {
    clearFailedSnapshotWrites()
    const conflictCode =
      err instanceof ApiError &&
      err.status === 409 &&
      typeof err.payload === 'object' &&
      err.payload !== null &&
      'code' in err.payload
        ? String((err.payload as Record<string, unknown>).code)
        : ''
    if (err instanceof ApiError && err.status === 409 && conflictCode !== 'date_schedule_conflict') {
      await refreshSequence()
      sequenceConflict.value = true
      showToast('服务端生效序列已被其他会话更新，请选择加载最新版本或确认覆盖', 'error')
    } else {
      showToast(err instanceof Error ? err.message : '应用序列失败', 'error')
    }
    return false
  } finally {
    applyingSequence.value = false
  }
}

function reloadServerSequence() {
  const latest = appState.sequencePreview?.sequence
  draftSequenceBlocks.value = JSON.parse(JSON.stringify(latest?.blocks ?? [])) as SequenceBlock[]
  draftSequenceRepeatMode.value = latest?.repeatMode || latest?.blocks?.[0]?.repeatMode || 'loop'
  draftBaseRevision.value = latest?.revision ?? 1
  sequenceDirty.value = false
  sequenceConflict.value = false
  showToast('已加载最新服务端生效序列', 'info')
}

// ==================== Left Column: 单次任务设置 (Single Task Editor + Collapsible Gear Panel) ====================
const singleEditingName = ref('')
const singleSteps = ref<StepInstance[]>([])
const singlePostAction = ref<PostAction>('release')
const singleTime = ref<string>('00:00')
const singleTimeSaved = ref(false)
const selectedStepId = ref<string>('')
const paramPanelOpen = ref(false) // Collapsed by default per 前端提醒.md!
const dryRunPreview = ref<{ ok: boolean; text: string } | null>(null)
const singleWarning = ref('')
const savingSingle = ref(false)
watch([singleEditingName, singleSteps], () => { singleWarning.value = '' }, { deep: true })

const selectedStep = computed(() => singleSteps.value.find((s) => s.id === selectedStepId.value) ?? null)
const selectedDef = computed(() =>
  selectedStep.value ? schemaMap.value.get(selectedStep.value.definitionId) ?? null : null,
)

function resetSingleEditor() {
  singleEditingName.value = ''
  singleWarning.value = ''
  singleSteps.value = buildCanonical8Steps(appState.schemas)
  singlePostAction.value = 'release'
  singleTime.value = '00:00'
  singleTimeSaved.value = false
  selectedStepId.value = singleSteps.value[0]?.id ?? ''
  paramPanelOpen.value = false
  dryRunPreview.value = null
}

function loadSingleTaskIntoEditor(taskId: string, overrideTime?: string) {
  const t = taskById(taskId)
  if (!t?.visual) return
  singleWarning.value = ''
  singleEditingName.value = t.name
  singleSteps.value = JSON.parse(JSON.stringify(t.visual.steps)) as StepInstance[]
  singlePostAction.value = t.visual.postAction || 'release'
  singleTime.value = overrideTime || t.defaultLocalTime || '00:00'
  singleTimeSaved.value = Boolean(overrideTime || t.defaultLocalTime)
  selectedStepId.value = singleSteps.value[0]?.id ?? ''
  dryRunPreview.value = null
  showToast(`已载入单次任务「${t.name}」副本进行编辑`, 'info')
}

watch(
  () => appState.schemas.length > 0,
  (ready) => {
    if (ready && singleSteps.value.length === 0) {
      resetSingleEditor()
    }
  },
  { immediate: true },
)

function toggleStepGear(stepId: string) {
  if (selectedStepId.value === stepId && paramPanelOpen.value) {
    paramPanelOpen.value = false
  } else {
    selectedStepId.value = stepId
    paramPanelOpen.value = true
  }
}

function findActiveSameNameSingle(name: string): SingleTask | undefined {
  const key = name.toLowerCase()
  return appState.tasks.find(
    (task) => !task.ephemeral && !task.archived && task.name.trim().toLowerCase() === key,
  )
}

function validateSingleName(name: string) {
  if (!name || name === '新任务') return '请填写任务名称，不能留空或使用「新任务」'
  if (/[\\/:*?"<>|]|\p{Cc}/u.test(singleEditingName.value)) return '名称含非法字符'
  const archivedConflict = appState.tasks.some(
    (task) => !task.ephemeral && task.archived && task.name.trim().toLowerCase() === name.toLowerCase(),
  )
  return archivedConflict ? `任务名「${name}」已被归档任务占用，请更换名称` : ''
}

function singleDraft(name: string) {
  return {
    name,
    mode: 'visual' as const,
    defaultLocalTime: singleTime.value || '00:00',
    visual: { schemaVersion: 2, postAction: singlePostAction.value, steps: singleSteps.value },
  }
}

async function saveSingle() {
  if (savingSingle.value) return
  if (overwriteConfirm.value?.kind === 'single') {
    closeOverwriteConfirm()
    return
  }
  const name = singleEditingName.value.trim()
  singleWarning.value = validateSingleName(name) || validateEditor('single')
  if (singleWarning.value) return
  const matched = findActiveSameNameSingle(name)
  if (matched) {
    await openOverwriteConfirm({
      kind: 'single',
      targetId: matched.id,
      targetName: matched.name,
    })
    return
  }
  await commitSaveSingle('')
}

async function commitSaveSingle(targetId: string) {
  if (savingSingle.value) return
  const name = singleEditingName.value.trim()
  singleWarning.value = validateSingleName(name) || validateEditor('single')
  if (singleWarning.value) return
  savingSingle.value = true
  const steps = singleSteps.value
  try {
    const draft = singleDraft(name)
    const saved = targetId
      ? await api.updateTask(targetId, draft)
      : await api.createTask(draft)
    if (singleSteps.value === steps && singleEditingName.value.trim() === name) {
      singleEditingName.value = saved.name
    }
    librarySingleTimeOverrides.value = {}
    await refreshTasksAndPlans()
    await refreshSequence()
    showToast(targetId ? `单次任务「${saved.name}」已覆盖更新` : `已新建单次任务「${saved.name}」`, 'success')
  } catch (err) {
    if (singleSteps.value === steps) singleWarning.value = err instanceof Error ? err.message : '保存失败'
  } finally {
    savingSingle.value = false
  }
}

async function runSingleDryRun() {
  try {
    const res = await api.dryRunDraft({
      name: singleEditingName.value,
      mode: 'visual',
      visual: { schemaVersion: 2, postAction: singlePostAction.value, steps: singleSteps.value },
    })
    dryRunPreview.value = { ok: res.ok, text: res.toml }
    showToast('当前单次任务草稿 --dry-run 预检通过', 'success')
  } catch (err) {
    dryRunPreview.value = { ok: false, text: err instanceof Error ? err.message : '预检失败' }
  }
}

// ==================== Right Top: 日任务排程 (75% Composer | 25% 日设置) ====================
const dailyEditingName = ref<string>('')
const dailyEntries = ref<PlanEntry[]>([])
const dailyConflictHint = ref<string>('')

function loadDailyPlanIntoEditor(planId: string, override?: PlanEntryOverride) {
  const dp = dailyPlanById(planId)
  if (!dp) return
  if (hasEffectiveDailyOverride(override)) {
    const removed = override?.removedSlotIds ?? []
    const timeOverrides = override?.timeOverrides ?? {}
    const effectiveEntries: PlanEntry[] = [
      ...dp.entries
        .filter((e) => !removed.includes(e.id))
        .map((e) => ({
          id: `de-${newDraftId()}`,
          planId: '',
          position: 0,
          taskId: e.taskId,
          localTime: timeOverrides[e.id] || e.localTime || '00:00',
        })),
      ...(override?.insertedTasks?.map((ins) => ({
        id: `de-${newDraftId()}`,
        planId: '',
        position: 0,
        taskId: ins.taskId,
        localTime: ins.localTime || '00:00',
      })) ?? []),
    ].sort((a, b) => (a.localTime || '00:00').localeCompare(b.localTime || '00:00'))
    effectiveEntries.forEach((e, i) => (e.position = i))
    dailyEditingName.value = override?.displayName || dp.name
    dailyEntries.value = effectiveEntries
    dailyConflictHint.value = validateDailyTimes()
    showToast(`已载入修改后的日任务「${dailyEditingName.value}」（${effectiveEntries.length} 个时段）`, 'info')
    return
  }
  dailyEditingName.value = dp.name
  dailyEntries.value = copyPlanEntries(dp.entries, dp.ephemeral)
  dailyConflictHint.value = ''
  showToast(`已载入日任务「${dp.name}」副本进行编辑`, 'info')
}

function suggestNextFreeTime(used: Set<string>, startHHMM: string): string {
  const [hStr, mStr] = (startHHMM || '00:00').split(':')
  const baseMin = (parseInt(hStr || '0', 10) || 0) * 60 + (parseInt(mStr || '0', 10) || 0)
  for (let offset = 5; offset < 1440; offset += 5) {
    const cand = (baseMin + offset) % 1440
    const s = `${String(Math.floor(cand / 60)).padStart(2, '0')}:${String(cand % 60).padStart(2, '0')}`
    if (!used.has(s)) return s
  }
  return '00:05'
}

function validateDailyTimes(): string {
  const seen = new Map<string, string>()
  const used = new Set(dailyEntries.value.map((e) => e.localTime || '00:00'))
  for (const e of dailyEntries.value) {
    const t = e.localTime || '00:00'
    if (seen.has(t)) {
      const suggestion = suggestNextFreeTime(used, t)
      return `时间冲突：「${taskNameById(e.taskId)}」与「${seen.get(t)}」同为 ${t}，请点击时间按钮调整为 ${suggestion} 或其他空闲时刻`
    }
    seen.set(t, taskNameById(e.taskId))
  }
  return ''
}

function applyDropToDailyComposer(drag: DragPayload, insertAt: number): { accepted: boolean; landingId: string } {
  if (drag.source === 'daily-composer' && drag.index !== undefined) {
    const from = drag.index
    if (from < 0 || from >= dailyEntries.value.length) return { accepted: false, landingId: '' }
    const [moved] = dailyEntries.value.splice(from, 1)
    let to = insertAt >= 0 ? insertAt : dailyEntries.value.length
    if (to > from) to -= 1
    to = Math.max(0, Math.min(dailyEntries.value.length, to))
    dailyEntries.value.splice(to, 0, moved)
    dailyEntries.value.forEach((e, i) => (e.position = i))
    return { accepted: true, landingId: moved.id }
  }
  const refId = drag.templateId || drag.id
  if (drag.kind === 'daily') {
    loadDailyPlanIntoEditor(refId, drag.override)
    return { accepted: true, landingId: '' }
  }
  if (drag.kind !== 'single') {
    showToast('日任务排程仅接受拖入「单次任务」（或拖入已有日任务载入编辑）', 'info')
    return { accepted: false, landingId: '' }
  }
  const incomingSlots = drag.override?.compositeTasks?.length
    ? [
        { taskId: refId, localTime: drag.localTime || '08:00' },
        ...drag.override.compositeTasks.map((c) => ({ taskId: c.taskId, localTime: c.localTime || '08:00' })),
      ].sort((a, b) => a.localTime.localeCompare(b.localTime))
    : [{ taskId: refId, localTime: drag.localTime || '00:00' }]
  const created: PlanEntry[] = incomingSlots.map((slot) => ({
    id: `de-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
    planId: '',
    position: 0,
    taskId: slot.taskId,
    localTime: slot.localTime,
  }))
  const idx = insertAt >= 0 ? Math.min(dailyEntries.value.length, insertAt) : dailyEntries.value.length
  dailyEntries.value.splice(idx, 0, ...created)
  dailyEntries.value.forEach((e, i) => (e.position = i))
  dailyConflictHint.value = validateDailyTimes()
  return { accepted: true, landingId: created[0].id }
}

function updateDailyEntryTime(entryId: string, newTime: string) {
  const e = dailyEntries.value.find((x) => x.id === entryId)
  if (e) {
    e.localTime = newTime
    dailyEntries.value.sort((a, b) => (a.localTime || '00:00').localeCompare(b.localTime || '00:00'))
    dailyConflictHint.value = validateDailyTimes()
  }
}

// ==================== Right Bottom: 周任务排程 (75% Composer | 25% 周设置 + Single-into-Daily iOS Expand) ====================
const weeklyEditingName = ref<string>('')
const weeklyEntries = ref<PlanEntry[]>([])
const weeklyConflictHint = ref<string>('')

// Hover-to-expand state for dragging SingleTask into the middle of a DailyTask inside WeeklyPlan
const hoverInsertTargetId = ref<string>('')
const expandedDailyEntryId = ref<string>('')
const forbiddenTargetId = ref<string>('')
let hoverExpandTimer: ReturnType<typeof setTimeout> | null = null

function earliestEntryTime(entry: PlanEntry): string {
  const slots = expandedDailySlots(entry)
  if (slots.length > 0) return slots[0].time || '00:00'
  return entry.localTime || '00:00'
}

function sortWeeklyEntries() {
  weeklyEntries.value.sort((a, b) => {
    const dw = weekdayRank(a.weekday) - weekdayRank(b.weekday)
    if (dw !== 0) return dw
    return earliestEntryTime(a).localeCompare(earliestEntryTime(b))
  })
  weeklyEntries.value.forEach((e, i) => (e.position = i))
}

function updateWeeklyEntryWeekday(entry: PlanEntry, wd: number) {
  entry.weekday = wd
  sortWeeklyEntries()
}

function updateWeeklyEntryTime(entry: PlanEntry, t: string) {
  entry.localTime = t
  sortWeeklyEntries()
}

function loadWeeklyPlanIntoEditor(planId: string) {
  const wp = planById(planId)
  if (!wp) return
  weeklyEditingName.value = wp.name
  weeklyEntries.value = copyPlanEntries(wp.entries, wp.ephemeral)
  sortWeeklyEntries()
  weeklyConflictHint.value = ''
  expandedDailyEntryId.value = ''
  showToast(`已载入周任务「${wp.name}」副本进行编辑`, 'info')
}

function clearWeeklyEntryHover() {
  hoverInsertTargetId.value = ''
  forbiddenTargetId.value = ''
  if (hoverExpandTimer) {
    clearTimeout(hoverExpandTimer)
    hoverExpandTimer = null
  }
}

function applyDropIntoWeeklyEntry(drag: DragPayload, entry: PlanEntry): boolean {
  const dragIsDailyFormat = drag.kind === 'daily' || Boolean(drag.override?.compositeTasks?.length)
  if (dragIsDailyFormat && isDailyFormattedEntry(entry)) {
    showToast('日格式块不能互相插入', 'error')
    return false
  }
  if (drag.kind !== 'single') return false
  if (drag.override?.compositeTasks?.length) return false
  if (drag.source === 'weekly-slot' && drag.originEntryId === entry.id) {
    return false
  }

  const refId = drag.templateId || drag.id
  // Case 1: SingleTask dropped into a DailyTask -> hybrid dual-color block keeping DailyTask name
  if (entry.dailyPlanId) {
    const dp = dailyPlanById(entry.dailyPlanId)
    const existingTimes = new Set<string>(expandedDailySlots(entry).map((s) => s.time))
    const desired = drag.localTime || '00:00'
    if (existingTimes.has(desired)) {
      const suggestion = suggestNextFreeTime(existingTimes, desired)
      weeklyConflictHint.value = `插入冲突：「${dp?.name}」内已有 ${desired} 的任务，已提示调整方向：请将插入单次任务时间改至 ${suggestion} 或其他空闲时段`
      expandedDailyEntryId.value = entry.id
      if (!entry.override) entry.override = { insertedTasks: [] }
      if (!entry.override.insertedTasks) entry.override.insertedTasks = []
      entry.override.insertedTasks.push({
        id: `ins-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
        taskId: refId,
        localTime: suggestion,
      })
      showToast(`已自动顺延至 ${suggestion} 插入「${dp?.name}」，可展开微调`, 'info')
      return true
    }
    if (!entry.override) entry.override = { insertedTasks: [] }
    if (!entry.override.insertedTasks) entry.override.insertedTasks = []
    entry.override.insertedTasks.push({
      id: `ins-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
      taskId: refId,
      localTime: desired,
    })
    expandedDailyEntryId.value = ''
    weeklyConflictHint.value = ''
    showToast(`已将「${drag.name}」插入「${dp?.name}」，转为双色混合块`, 'success')
    return true
  }

  // Case 2: SingleTask dropped onto SingleTask -> base turns into Daily-formatted block (retains SingleTask color & base name!)
  if (entry.taskId) {
    const existingTimes = new Set<string>([
      entry.localTime || '08:00',
      ...(entry.override?.compositeTasks?.map((x) => x.localTime) ?? []),
    ])
    const desired = drag.localTime || '00:00'
    const baseName = entry.override?.displayName || taskNameById(entry.taskId)
    if (!entry.override) entry.override = { compositeTasks: [], displayName: baseName }
    if (!entry.override.compositeTasks) entry.override.compositeTasks = []
    if (existingTimes.has(desired)) {
      const suggestion = suggestNextFreeTime(existingTimes, desired)
      weeklyConflictHint.value = `合体时间冲突：「${baseName}」内已有 ${desired} 的时段，已自动顺延至 ${suggestion}，可展开微调时间`
      expandedDailyEntryId.value = entry.id
      entry.override.compositeTasks.push({
        id: `cmp-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
        taskId: refId,
        localTime: suggestion,
      })
      showToast(`已合体为日格式单次块「${baseName}」（已顺延至 ${suggestion}）`, 'info')
      return true
    }
    entry.override.compositeTasks.push({
      id: `cmp-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
      taskId: refId,
      localTime: desired,
    })
    expandedDailyEntryId.value = ''
    weeklyConflictHint.value = ''
    showToast(`已合体为日格式单次块「${baseName}」（保持单次配色）`, 'success')
    return true
  }
  return false
}

function applyDropToWeeklyComposer(drag: DragPayload, insertAt: number): { accepted: boolean; landingId: string } {
  if (drag.source === 'weekly-composer' && drag.index !== undefined) {
    const from = drag.index
    if (from < 0 || from >= weeklyEntries.value.length) return { accepted: false, landingId: '' }
    const [moved] = weeklyEntries.value.splice(from, 1)
    let to = insertAt >= 0 ? insertAt : weeklyEntries.value.length
    if (to > from) to -= 1
    to = Math.max(0, Math.min(weeklyEntries.value.length, to))
    weeklyEntries.value.splice(to, 0, moved)
    weeklyEntries.value.forEach((e, i) => (e.position = i))
    return { accepted: true, landingId: moved.id }
  }
  if (drag.kind === 'weekly') {
    loadWeeklyPlanIntoEditor(drag.templateId || drag.id)
    return { accepted: true, landingId: '' }
  }
  weeklyConflictHint.value = ''
  const nextWd = weeklyEntries.value.length > 0 ? ((weeklyEntries.value[weeklyEntries.value.length - 1].weekday ?? 0) + 1) % 7 : 1
  const id = `we-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 5)}`
  const idx = insertAt >= 0 ? Math.min(weeklyEntries.value.length, insertAt) : weeklyEntries.value.length
  const refId = drag.templateId || drag.id
  const override = cloneOverride(drag.override)
  if (drag.kind === 'daily') {
    weeklyEntries.value.splice(idx, 0, {
      id,
      planId: '',
      position: idx,
      dailyPlanId: refId,
      weekday: nextWd,
      ...(override ? { override } : {}),
    })
    sortWeeklyEntries()
    return { accepted: true, landingId: id }
  }
  if (drag.kind === 'single') {
    weeklyEntries.value.splice(idx, 0, {
      id,
      planId: '',
      position: idx,
      taskId: refId,
      weekday: nextWd,
      localTime: drag.localTime || '08:00',
      ...(override ? { override } : {}),
    })
    sortWeeklyEntries()
    return { accepted: true, landingId: id }
  }
  return { accepted: false, landingId: '' }
}

function hybridGradientStyle(entry: PlanEntry) {
  if (entry.dailyPlanId && entry.override?.insertedTasks?.length) {
    const removed = entry.override.removedSlotIds ?? []
    const baseCount = dailyPlanById(entry.dailyPlanId)?.entries.filter((d) => !removed.includes(d.id)).length ?? 0
    const insCount = entry.override.insertedTasks.length
    const dailyPct = Math.round((baseCount / Math.max(1, baseCount + insCount)) * 100)
    return {
      borderColor: 'var(--block-daily)',
      background: `linear-gradient(110deg, var(--block-daily-soft) 0% ${dailyPct}%, var(--block-single-soft) ${dailyPct}% 100%)`,
    }
  }
  if (entry.dailyPlanId) {
    return { borderColor: 'var(--block-daily)', background: 'var(--block-daily-soft)' }
  }
  return { borderColor: 'var(--block-single)', background: 'var(--block-single-soft)' }
}

function isDailyFormattedEntry(entry: PlanEntry): boolean {
  return Boolean(entry.dailyPlanId || (entry.taskId && entry.override?.compositeTasks?.length))
}

interface WeeklySlot {
  id: string
  taskId?: string
  time: string
  name: string
  removable: boolean
  editable: boolean
  overridden?: boolean
  kind: 'daily-base' | 'daily-ins' | 'single-base' | 'single-cmp'
}

function expandedDailySlots(entry: PlanEntry): WeeklySlot[] {
  if (entry.dailyPlanId) {
    const dp = dailyPlanById(entry.dailyPlanId)
    const overrides = entry.override?.timeOverrides ?? {}
    const removed = entry.override?.removedSlotIds ?? []
    const list = [
      ...(dp?.entries
        .filter((d) => !removed.includes(d.id))
        .map((d) => {
          const baseTime = d.localTime || '00:00'
          const effectiveTime = overrides[d.id] || baseTime
          return {
            id: d.id,
            taskId: d.taskId,
            time: effectiveTime,
            name: taskNameById(d.taskId),
            removable: true,
            editable: true,
            overridden: Boolean(overrides[d.id] && overrides[d.id] !== baseTime),
            kind: 'daily-base' as const,
          }
        }) ?? []),
      ...(entry.override?.insertedTasks?.map((ins) => ({
        id: ins.id,
        taskId: ins.taskId,
        time: ins.localTime,
        name: taskNameById(ins.taskId),
        removable: true,
        editable: true,
        overridden: false,
        kind: 'daily-ins' as const,
      })) ?? []),
    ]
    return list.sort((a, b) => a.time.localeCompare(b.time))
  }
  const list = [
    {
      id: `base-${entry.id}`,
      taskId: entry.taskId,
      time: entry.localTime || '08:00',
      name: taskNameById(entry.taskId),
      removable: true,
      editable: true,
      overridden: false,
      kind: 'single-base' as const,
    },
    ...(entry.override?.compositeTasks?.map((cmp) => ({
      id: cmp.id,
      taskId: cmp.taskId,
      time: cmp.localTime,
      name: taskNameById(cmp.taskId),
      removable: true,
      editable: true,
      overridden: false,
      kind: 'single-cmp' as const,
    })) ?? []),
  ]
  return list.sort((a, b) => a.time.localeCompare(b.time))
}

function updateExpandedSlotTime(
  entry: PlanEntry,
  slot: { id: string; kind: 'daily-base' | 'daily-ins' | 'single-base' | 'single-cmp' },
  newTime: string,
) {
  if (slot.kind === 'daily-base') {
    if (!entry.override) entry.override = {}
    if (!entry.override.timeOverrides) entry.override.timeOverrides = {}
    entry.override.timeOverrides[slot.id] = newTime
    sortWeeklyEntries()
    return
  }
  if (slot.kind === 'single-base') {
    entry.localTime = newTime
    sortWeeklyEntries()
    return
  }
  if (slot.kind === 'single-cmp') {
    const target = entry.override?.compositeTasks?.find((x) => x.id === slot.id)
    if (target) target.localTime = newTime
    sortWeeklyEntries()
    return
  }
  if (slot.kind === 'daily-ins') {
    const target = entry.override?.insertedTasks?.find((x) => x.id === slot.id)
    if (target) target.localTime = newTime
    sortWeeklyEntries()
  }
}

function pressWeeklySlot(ev: PointerEvent, entry: PlanEntry, slot: WeeklySlot) {
  pressSlot('weekly-slot', ev, slot, { originEntryId: entry.id }, () => removeExpandedSlot(entry, slot))
}

function removeExpandedSlot(entry: PlanEntry, slot: WeeklySlot) {
  if (slot.kind === 'daily-base') {
    const ov = (entry.override ??= {})
    const removed = (ov.removedSlotIds ??= [])
    if (!removed.includes(slot.id)) removed.push(slot.id)
    if (ov.timeOverrides) delete ov.timeOverrides[slot.id]
  } else if (slot.kind === 'daily-ins' && entry.override?.insertedTasks) {
    entry.override.insertedTasks = entry.override.insertedTasks.filter((x) => x.id !== slot.id)
  } else if (slot.kind === 'single-base') {
    const next = entry.override?.compositeTasks?.shift()
    if (!next) {
      weeklyEntries.value = weeklyEntries.value.filter((x) => x.id !== entry.id)
      if (expandedDailyEntryId.value === entry.id) expandedDailyEntryId.value = ''
      weeklyConflictHint.value = ''
      sortWeeklyEntries()
      return
    }
    entry.taskId = next.taskId
    entry.localTime = next.localTime
    if (entry.override) entry.override.displayName = taskNameById(next.taskId)
    if (entry.override?.compositeTasks?.length === 0) {
      delete entry.override.compositeTasks
      expandedDailyEntryId.value = ''
    }
  } else if (slot.kind === 'single-cmp' && entry.override?.compositeTasks) {
    entry.override.compositeTasks = entry.override.compositeTasks.filter((x) => x.id !== slot.id)
    if (entry.override.compositeTasks.length === 0) {
      delete entry.override.compositeTasks
      expandedDailyEntryId.value = ''
    }
  }
  if (expandedDailySlots(entry).length === 0) {
    weeklyEntries.value = weeklyEntries.value.filter((x) => x.id !== entry.id)
    if (expandedDailyEntryId.value === entry.id) expandedDailyEntryId.value = ''
  }
  weeklyConflictHint.value = ''
  sortWeeklyEntries()
}

const savingPlan = ref({ daily: false, weekly: false })

const singleSaveBtnEl = ref<HTMLButtonElement | null>(null)
const dailySaveBtnEl = ref<HTMLButtonElement | null>(null)
const weeklySaveBtnEl = ref<HTMLButtonElement | null>(null)
const overwritePopoverEl = ref<HTMLElement | null>(null)

interface OverwriteConfirmState {
  kind: EditorKind
  targetId: string
  targetName: string
}

const overwriteConfirm = ref<OverwriteConfirmState | null>(null)
const overwritePopoverPos = ref({ left: 0, top: 0, opensUp: true })

function overwriteAnchorEl(kind: EditorKind): HTMLButtonElement | null {
  if (kind === 'single') return singleSaveBtnEl.value
  if (kind === 'daily') return dailySaveBtnEl.value
  return weeklySaveBtnEl.value
}

function positionOverwritePopover(targetState = overwriteConfirm.value) {
  if (!targetState) return
  const anchor = overwriteAnchorEl(targetState.kind)
  if (!anchor) return
  const rect = anchor.getBoundingClientRect()
  const pad = 8
  const gap = 8
  const popW = overwritePopoverEl.value?.offsetWidth || 256
  const popH = overwritePopoverEl.value?.offsetHeight || 104
  const spaceAbove = rect.top - pad - gap
  const opensUp = spaceAbove >= popH || spaceAbove >= window.innerHeight - rect.bottom - pad - gap
  const left = Math.max(pad, Math.min(rect.left + rect.width / 2 - popW / 2, window.innerWidth - popW - pad))
  const top = opensUp
    ? Math.max(pad, rect.top - gap - popH)
    : Math.min(window.innerHeight - pad - popH, rect.bottom + gap)
  overwritePopoverPos.value = { left, top, opensUp }
}

async function openOverwriteConfirm(state: OverwriteConfirmState) {
  positionOverwritePopover(state)
  overwriteConfirm.value = state
  await nextTick()
  positionOverwritePopover()
}

function closeOverwriteConfirm() {
  overwriteConfirm.value = null
}

function onOverwriteDocPointerDown(e: PointerEvent) {
  const state = overwriteConfirm.value
  if (!state) return
  const target = e.target as Node | null
  if (!target) return
  if (overwritePopoverEl.value?.contains(target)) return
  if (overwriteAnchorEl(state.kind)?.contains(target)) return
  overwriteConfirm.value = null
}

function onOverwriteDocKeyDown(e: KeyboardEvent) {
  if (overwriteConfirm.value && e.key === 'Escape') {
    overwriteConfirm.value = null
  }
}

function onOverwriteViewportChange() {
  if (overwriteConfirm.value) positionOverwritePopover()
}

watch([singleEditingName, dailyEditingName, weeklyEditingName], () => {
  overwriteConfirm.value = null
})

async function confirmOverwriteSave() {
  const state = overwriteConfirm.value
  if (!state) return
  overwriteConfirm.value = null
  if (state.kind === 'single') {
    await commitSaveSingle(state.targetId)
    return
  }
  await commitSaveEditorPlan(state.kind, state.targetId)
}

async function saveEditorPlan(kind: Plan['kind']) {
  if (savingPlan.value[kind]) return
  if (overwriteConfirm.value?.kind === kind) {
    closeOverwriteConfirm()
    return
  }
  const daily = kind === 'daily'
  const label = daily ? '日' : '周'
  const warning = daily ? dailyConflictHint : weeklyConflictHint
  const name = (daily ? dailyEditingName : weeklyEditingName).value.trim()
  warning.value = validateEditor(kind) || validatePlanName(name, label)
  if (warning.value) return

  const pool = daily ? dailyPlans.value : weeklyPlans.value
  const matched = pool.find((p) => p.plan.name.trim().toLowerCase() === name.toLowerCase())
  if (matched) {
    await openOverwriteConfirm({
      kind,
      targetId: matched.plan.id,
      targetName: matched.plan.name,
    })
    return
  }

  await commitSaveEditorPlan(kind, '')
}

function prepareEntriesForPlanSave(source: PlanEntry[], targetPlanId: string): PlanEntry[] {
  const entries: PlanEntry[] = JSON.parse(JSON.stringify(source))
  const usedIds = new Set<string>()
  entries.forEach((entry, position) => {
    const canKeepId = Boolean(targetPlanId && entry.planId === targetPlanId && entry.id && !usedIds.has(entry.id))
    if (!canKeepId) {
      entry.id = `entry-${newDraftId()}`
    }
    usedIds.add(entry.id)
    entry.planId = targetPlanId
    entry.position = position
  })
  return entries
}

async function commitSaveEditorPlan(kind: Plan['kind'], targetId: string) {
  if (savingPlan.value[kind]) return
  const daily = kind === 'daily'
  const label = daily ? '日' : '周'
  const warning = daily ? dailyConflictHint : weeklyConflictHint
  const name = (daily ? dailyEditingName : weeklyEditingName).value.trim()
  warning.value = validateEditor(kind) || validatePlanName(name, label)
  if (warning.value) return

  // Capture the working object before awaiting nested snapshot writes so switching
  // the editor mid-request cannot corrupt the save target.
  const editor = daily ? dailyEntries : weeklyEntries
  const source = editor.value
  if (!daily) sortWeeklyEntries()
  const entries = prepareEntriesForPlanSave(source, targetId)
  if (daily) entries.sort((a, b) => (a.localTime || '00:00').localeCompare(b.localTime || '00:00'))
  const existing = targetId ? appState.plans.find((p) => p.plan.id === targetId)?.schedule : undefined
  const schedule = {
    enabled: existing?.enabled ?? false,
    timezone: existing?.timezone || appState.settings?.settings.timezone || 'Asia/Shanghai',
    catchupSec: existing?.catchupSec ?? 7200,
  }
  savingPlan.value[kind] = true
  try {
    const plan = {
      kind,
      name,
      entries: await materializeSnapshots(entries.map((entry, position) => ({ ...entry, position }))),
    }
    const saved = targetId ? await api.updatePlan(targetId, plan, schedule) : await api.createPlan(plan, schedule)
    await refreshTasksAndPlans()
    if (editor.value === source) {
      editor.value = copyPlanEntries(saved.plan.entries, false)
    }
    librarySingleTimeOverrides.value = {}
    await refreshSequence()
    showToast(targetId ? `${label}任务「${saved.plan.name}」已覆盖更新` : `已新建${label}任务「${saved.plan.name}」`, 'success')
  } catch (err) {
    clearFailedSnapshotWrites()
    if (editor.value === source) warning.value = err instanceof Error ? err.message : `保存${label}任务失败`
  } finally {
    savingPlan.value[kind] = false
  }
}

function validatePlanName(name: string, kind: '日' | '周') {
  if (!name || name === '新任务') return `请填写${kind}任务名称，不能留空或使用「新任务」`
  const raw = kind === '日' ? dailyEditingName.value : weeklyEditingName.value
  if (/[\\/:*?"<>|]|\p{Cc}/u.test(raw)) return '名称含非法字符'
  return ''
}

function validateEditor(kind: EditorKind) {
  if (kind === 'single') return singleSteps.value.some((step) => step.enabled) ? '' : '请至少启用一个任务步骤'
  if (kind === 'daily') return dailyEntries.value.length ? validateDailyTimes() : '请先拖入至少一个单次任务'
  return weeklyEntries.value.length ? '' : '请先拖入日任务或单次任务组成周任务'
}

function newDraftId() {
  return Array.from(crypto.getRandomValues(new Uint32Array(3)), (n) => n.toString(36)).join('-')
}

function copyPlanEntries(source: PlanEntry[], freshIds = false): PlanEntry[] {
  const entries: PlanEntry[] = JSON.parse(JSON.stringify(source))
  // plan_entry.id is globally unique. Assign IDs before any instance-local
  // time overrides can reference them, then keep those IDs on persistence.
  if (freshIds) {
    entries.forEach((entry, position) => {
      entry.id = `entry-${newDraftId()}`
      entry.planId = ''
      entry.position = position
    })
  }
  return entries
}

function captureEditor(kind: EditorKind): Omit<DragPayload, 'cardKey'> | undefined {
  const warning = { single: singleWarning, daily: dailyConflictHint, weekly: weeklyConflictHint }[kind]
  warning.value = validateEditor(kind)
  if (warning.value) return
  const id = `eph-${newDraftId()}`
  const fallback = { single: '单次任务', daily: '日任务', weekly: '周任务' }[kind]
  const input = { single: singleEditingName, daily: dailyEditingName, weekly: weeklyEditingName }[kind].value.trim()
  const name = input && input !== '新任务' ? input : fallback
  const common = { id, name, ephemeral: true, revision: 0, updatedAt: Date.now() }
  if (kind === 'single') {
    const draft = singleDraft(name)
    const snapshot: SingleTask = { ...common, ...draft, archived: false }
    snapshot.visual = JSON.parse(JSON.stringify(draft.visual))
    return { source: 'editor', kind, id, name, snapshot, localTime: draft.defaultLocalTime }
  }
  const entries = copyPlanEntries(kind === 'daily' ? dailyEntries.value : weeklyEntries.value, true)
  const snapshot: Plan = { ...common, kind, entries }
  return { source: 'editor', kind, id, name, snapshot }
}

// ==================== Right-Click & Mobile Long-Press Context Menu ====================
const ctxMenu = ref<{
  visible: boolean
  x: number
  y: number
  source: 'library' | 'sequence'
  kind: SequenceBlockKind
  id: string
  refId: string
  name: string
}>({ visible: false, x: 0, y: 0, source: 'library', kind: 'single', id: '', refId: '', name: '' })

const manualExclusiveConfirm = ref<{ taskId: string; name: string } | null>(null)

const templateLabels = { single: '单次', daily: '日', weekly: '周' } as const
const deleteDialog = ref<HTMLDialogElement | null>(null)
const pendingDelete = ref<{
  kind: keyof typeof templateLabels
  refId: string
  name: string
  error: string
}>()
const deletingTemplate = ref(false)

watch(deleteDialog, (dialog) => dialog?.showModal(), { flush: 'post' })

function requestTemplateDelete(kind: SequenceBlockKind, refId: string, name: string) {
  if (kind === 'date_schedule' || deletingTemplate.value) return
  pendingDelete.value = { kind, refId, name, error: '' }
}

function cancelTemplateDelete() {
  if (!deletingTemplate.value) pendingDelete.value = undefined
}

async function confirmTemplateDelete() {
  const target = pendingDelete.value
  if (!target || deletingTemplate.value) return
  const { kind, refId, name } = target
  deletingTemplate.value = true
  target.error = ''
  try {
    if (kind === 'single') await api.deleteTask(refId)
    else await api.deletePlan(refId)
    if (kind === 'single') {
      delete librarySingleTimeOverrides.value[refId]
    }
    pendingDelete.value = undefined
    try {
      await Promise.all([refreshTasksAndPlans(), refreshSequence()])
      showToast(`已删除「${name}」`, 'success')
    } catch {
      showToast(`已删除「${name}」，列表刷新失败，请刷新页面`, 'error')
    }
  } catch (err) {
    target.error = err instanceof Error ? err.message : '删除失败，请重试'
  } finally {
    deletingTemplate.value = false
  }
}

const ctxMenuItems = computed<ContextMenuItem[]>(() => {
  if (ctxMenu.value.source === 'sequence') {
    const items: ContextMenuItem[] = []
    if (ctxMenu.value.kind !== 'date_schedule') {
      items.push({ id: 'edit', label: '载入原编辑器' })
    }
    items.push({ id: 'remove', label: '从生效序列移出', danger: true })
    return items
  }
  return [
    { id: 'edit', label: '载入编辑' },
    // Per user Q4 rule: 立即执行 ONLY enabled on single tasks; gray disabled on daily/weekly!
    { id: 'run-now', label: '立即执行', disabled: ctxMenu.value.kind !== 'single' },
    { id: 'delete', label: '删除', danger: true },
  ]
})

async function runManualSingleTask(taskId: string, name: string, force = false) {
  if (
    !force &&
    appState.overview?.exclusiveWindow?.active &&
    appState.overview.exclusiveWindow.kind === 'date_schedule'
  ) {
    manualExclusiveConfirm.value = { taskId, name }
    return
  }
  manualExclusiveConfirm.value = null
  try {
    await api.runManual(taskId, force)
    await refreshOverview()
    showToast(`已立即提交单次任务「${name}」`, 'success')
  } catch (err) {
    const isExclusive =
      err instanceof ApiError &&
      err.status === 409 &&
      typeof err.payload === 'object' &&
      err.payload !== null &&
      (err.payload as Record<string, unknown>).error === 'exclusive_window_active'
    if (isExclusive && !force) {
      await refreshOverview()
      manualExclusiveConfirm.value = { taskId, name }
      return
    }
    showToast(err instanceof Error ? err.message : '执行失败', 'error')
  }
}

function openContextMenu(
  pos: { x: number; y: number },
  source: 'library' | 'sequence',
  kind: SequenceBlockKind,
  id: string,
  refId: string,
  name: string,
) {
  ctxMenu.value = { visible: true, x: pos.x, y: pos.y, source, kind, id, refId, name }
}

async function handleContextSelect(action: string) {
  const target = ctxMenu.value
  if (action === 'remove') {
    removeSequenceBlock(target.id)
    return
  }
  if (action === 'edit') {
    const seqBlk = target.source === 'sequence' ? draftSequenceBlocks.value.find((b) => b.id === target.id) : undefined
    if (target.kind === 'single') loadSingleTaskIntoEditor(target.refId, seqBlk?.localTime)
    else if (target.kind === 'daily') loadDailyPlanIntoEditor(target.refId, seqBlk?.override)
    else if (target.kind === 'weekly') loadWeeklyPlanIntoEditor(target.refId)
    return
  }
  if (action === 'run-now' && target.kind === 'single') {
    await runManualSingleTask(target.refId, target.name, false)
    return
  }
  if (action === 'delete' && target.source === 'library') {
    requestTemplateDelete(target.kind, target.refId, target.name)
  }
}
</script>

<template>
  <div ref="workspaceEl" class="ez-tasks-workspace flex min-w-0 flex-1 flex-col">
    <!-- ==================== STICKY TOP HEADER ZONE (0px outer radius: Left 生效任务序列 | Right 可用任务) ==================== -->
    <div
      ref="headerEl"
      data-drop-layer
      class="ez-shell-square sticky top-0 z-30 max-h-[48dvh] shrink-0 overflow-y-auto border-b"
    >
      <div class="grid grid-cols-1 divide-y divide-[var(--border-subtle)] sm:grid-cols-2 sm:divide-x sm:divide-y-0 lg:grid-cols-12">
        <!-- Top-Left: 生效任务序列 (Flex Box + Horizontal Timeline + Gray->Green Apply Button) -->
        <section
          data-drop-zone="sequence"
          class="flex flex-col justify-between gap-2 p-3 transition-colors lg:col-span-5"
          :class="{ 'ez-drop-active': sequenceDropActive }"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex min-w-0 flex-1 basis-32 flex-wrap items-center gap-2">
              <div class="flex shrink-0 items-center gap-2">
                <h2 class="text-xs font-extrabold tracking-wide text-[var(--text-primary)]">生效任务序列</h2>
                <span class="rounded bg-[var(--bg-surface-hover)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--text-muted)]">
                  {{ draftSequenceBlocks.length }}/{{ maxSeqBlocks }}
                </span>
              </div>
              <span class="inline-flex items-center gap-1 rounded-full bg-[var(--block-date-soft)] px-2.5 py-0.5 text-[11px] font-semibold text-[var(--block-date)]">
                <Sparkles class="h-3 w-3 shrink-0" />
                独占期规则：排班生效期间不执行其他任务，结束后不补跑
              </span>
            </div>

            <div class="ml-auto flex shrink-0 items-center gap-2">
              <!-- Sequence-level Lifecycle Selector (governs the entire Active Sequence, placed left of 应用) -->
              <IosSelect
                :model-value="draftSequenceRepeatMode"
                :options="REPEAT_MODE_OPTIONS"
                compact
                @update:model-value="updateSequenceRepeatMode($event as RepeatMode)"
              />

              <button
                type="button"
                :disabled="!sequenceDirty || applyingSequence"
                class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-lg px-3 py-1 text-xs font-bold transition-colors"
                :class="
                  sequenceDirty
                    ? 'bg-[var(--success)] text-white shadow-sm hover:opacity-95'
                    : 'cursor-not-allowed bg-[var(--bg-surface-hover)] text-[var(--text-muted)]'
                "
                @click="applySequence(false)"
              >
                <Check class="h-3.5 w-3.5" />
                {{ applyingSequence ? '应用中…' : '应用' }}
              </button>
            </div>
          </div>

          <div
            v-if="sequenceConflict"
            class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--warning)]/50 bg-[var(--warning)]/10 px-2.5 py-1.5 text-[11px] text-[var(--warning)]"
          >
            <span>检测到服务端序列已更新（版本 v{{ appState.sequencePreview?.sequence.revision }}），为防误覆盖已暂停提交。</span>
            <div class="flex items-center gap-1.5">
              <button
                type="button"
                class="cursor-pointer rounded bg-[var(--bg-surface)] px-2 py-0.5 font-semibold text-[var(--text-primary)] hover:bg-[var(--bg-surface-hover)]"
                @click="reloadServerSequence"
              >
                加载最新序列
              </button>
              <button
                type="button"
                class="cursor-pointer rounded bg-[var(--warning)] px-2 py-0.5 font-semibold text-white hover:opacity-90"
                @click="applySequence(true)"
              >
                仍以本地草稿覆盖
              </button>
            </div>
          </div>

          <!-- Sequence Blocks Flex Box (supports drag-in AND drag-to-reorder!) -->
          <div class="flex min-h-[76px] flex-wrap items-center gap-2 rounded-xl border border-dashed border-[var(--border-strong)] bg-[var(--bg-surface-subtle)]/70 p-2">
            <div v-if="draftSequenceBlocks.length === 0 && !sequenceDropActive" class="w-full py-3 text-center text-[11px] text-[var(--text-muted)]">
              按住右侧「可用任务」卡片拖放到此处，排入串行生效序列（块之间可拖动调序）
            </div>

            <template v-for="(blk, idx) in draftSequenceBlocks" :key="blk.id">
              <!-- Positional magnetic slot before index idx -->
              <div
                v-if="sequenceDropActive && heldDrag?.hoverInsertIndex === idx"
                class="ez-snap-placeholder flex h-[66px] w-[132px] items-center justify-center self-end text-[11px] font-semibold text-[var(--accent)]"
              >
                松手放到此处
              </div>

              <div
                data-reorder-item
                :data-landing-id="blk.id"
                class="group/seqblk relative rounded-xl"
                :class="{ 'ez-land-pulse': settledItemId === blk.id }"
              >
                <button
                  type="button"
                  title="移出序列"
                  class="ez-no-drag absolute -top-1.5 -right-1.5 z-10 flex h-4 w-4 cursor-pointer items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[10px] leading-none text-[var(--text-muted)] opacity-0 shadow-xs transition group-hover/seqblk:opacity-100 hover:border-[var(--danger)] hover:text-[var(--danger)]"
                  @pointerdown.stop
                  @click.stop="removeSequenceBlock(blk.id)"
                >
                  ×
                </button>

                <TaskBlockCard
                  :id="blk.id"
                  :kind="blk.kind"
                  :name="blk.name"
                  :time-label="
                    blk.kind === 'date_schedule'
                      ? blk.startDate && blk.endDate
                        ? `${blk.startDate.slice(5)}~${blk.endDate.slice(5)}`
                        : '日期排班'
                      : blk.kind === 'weekly'
                        ? '按周'
                        : blk.kind === 'daily' || blk.override?.compositeTasks?.length
                          ? `${sequenceDailyEditableSlots(blk)?.length ?? 0} 个时段`
                          : blk.localTime || '00:00'
                  "
                  :chain="sequenceBlockChain(blk)"
                  :hybrid-ratio="blk.kind === 'daily' ? (blk.colorRatio || computeDailyBlockHybridRatio(blk.refId, blk.override)) : 0"
                  :editable-time="blk.kind === 'single' && !blk.override?.compositeTasks?.length"
                  :editable-slots="sequenceDailyEditableSlots(blk)"
                  :dragging="heldDrag?.payload.cardKey === `seq:${blk.id}`"
                  :landing="landingItemId === blk.id"
                  @time-change="updateSequenceBlockTime(blk.id, $event)"
                  @slot-time-change="updateSequenceBlockSlotTime(blk.id, $event.slotId, $event.time)"
                  @pick-up="pickUpCard($event, { source: 'sequence', placedId: blk.id, kind: blk.kind, id: blk.refId, name: blk.name, localTime: blk.localTime, override: cloneOverride(blk.override), index: idx }, `seq:${blk.id}`)"
                  @context-menu="openContextMenu($event, 'sequence', blk.kind, blk.id, blk.refId, blk.name)"
                />
              </div>

              <span
                v-if="idx < draftSequenceBlocks.length - 1"
                class="flex shrink-0 items-center self-center"
                title="序列流向"
              >
                <FlowArrowIcon />
              </span>
            </template>

            <!-- Magnetic drop-target slot at end -->
            <div
              v-if="sequenceDropActive && (heldDrag?.hoverInsertIndex === -1 || (heldDrag?.hoverInsertIndex ?? 0) >= draftSequenceBlocks.length)"
              class="ez-snap-placeholder flex h-[66px] w-[132px] items-center justify-center self-end text-[11px] font-semibold text-[var(--accent)]"
            >
              松手放到此处
            </div>
          </div>

          <!-- Horizontal Timeline below Sequence Blocks (Date + Time below, block above, connected spine) -->
          <div v-if="timelinePoints.length > 0" class="flex items-center overflow-x-auto border-t border-[var(--border-subtle)] pt-1.5 pb-0.5">
            <div
              v-for="(pt, idx) in timelinePoints.slice(0, 8)"
              :key="`${pt.blockId}-${idx}`"
              class="flex shrink-0 flex-col items-center px-2 text-[10px]"
            >
              <span class="max-w-[84px] truncate font-semibold text-[var(--text-primary)]">{{ pt.taskName }}</span>
              <div class="relative my-1 flex w-full items-center justify-center">
                <span
                  v-if="idx > 0"
                  class="pointer-events-none absolute top-1/2 right-1/2 -left-2 h-[1.5px] -translate-y-1/2 bg-[var(--border-strong)]"
                />
                <span
                  v-if="idx < Math.min(timelinePoints.length, 8) - 1"
                  class="pointer-events-none absolute top-1/2 -right-2 left-1/2 h-[1.5px] -translate-y-1/2 bg-[var(--border-strong)]"
                />
                <span
                  class="relative z-10 h-2 w-2 rounded-full ring-2 ring-[var(--bg-surface)]"
                  :style="{
                    backgroundColor:
                      pt.kind === 'weekly'
                        ? 'var(--block-weekly)'
                        : pt.kind === 'daily'
                          ? 'var(--block-daily)'
                          : pt.kind === 'date_schedule'
                            ? 'var(--block-date)'
                            : 'var(--block-single)',
                  }"
                />
              </div>
              <span class="font-mono text-[9.5px] text-[var(--text-muted)]">{{ pt.date.slice(5) }} {{ pt.localTime }}</span>
            </div>
          </div>
        </section>

        <!-- Top-Right: 可用任务 (Flex Box + Sliding Single/Daily/Weekly Switcher + 1:2 Cards) -->
        <section class="flex flex-col gap-2 p-3 lg:col-span-7">
          <div class="flex items-center justify-between gap-2">
            <h2 class="mr-auto text-xs font-extrabold tracking-wide text-[var(--text-primary)]">可用任务</h2>

            <div
              data-drop-zone="library-trash"
              title="拖入可用任务以删除模板"
              class="group/bin relative -mt-3 flex shrink-0 items-center justify-center self-start rounded-b-xl border-x border-t-0 border-b px-3.5 pt-2.5 pb-1.5 text-[var(--danger)] transition-all duration-200"
              :class="libraryTrashActive
                ? 'scale-[1.03] border-[var(--danger)] bg-[var(--danger-soft)] shadow-sm'
                : 'border-[var(--danger)]/75'"
            >
              <Trash2 class="h-4 w-4" />
              <span class="pointer-events-none absolute top-full z-10 mt-1 hidden whitespace-nowrap rounded-md bg-[var(--bg-surface)] px-2 py-1 text-[10px] font-semibold shadow-sm group-hover/bin:block">删除模板</span>
            </div>

            <!-- Sliding Pill Switcher: 单次 / 日 / 周 -->
            <div data-weekly-drag-source class="relative inline-grid grid-cols-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-0.5 text-[11px] font-semibold">
              <button
                v-for="tab in ([['single', '单次'], ['daily', '日'], ['weekly', '周']] as const)"
                :key="tab[0]"
                type="button"
                class="ez-press cursor-pointer rounded-md px-3 py-1 transition-colors"
                :class="
                  libraryTab === tab[0]
                    ? 'bg-[var(--accent)] text-[var(--accent-fg)] shadow-xs'
                    : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                "
                @click="libraryTab = tab[0]"
              >
                {{ tab[1] }}
              </button>
            </div>
          </div>

          <div class="flex min-h-[76px] flex-wrap items-center gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/55 p-2">
            <template v-if="libraryTab === 'single'">
              <TaskBlockCard
                v-for="t in visualTasks"
                data-weekly-drag-source
                :key="t.id"
                :id="t.id"
                kind="single"
                :name="t.name"
                :editable-time="true"
                :time-label="effectiveLibrarySingleTime(t)"
                @time-change="librarySingleTimeOverrides[t.id] = $event"
                :chain="singleTaskChain(t)"
                :dragging="heldDrag?.payload.cardKey === `lib:single:${t.id}`"
                @pick-up="pickUpCard($event, { source: 'library', kind: 'single', id: t.id, name: t.name, localTime: effectiveLibrarySingleTime(t) }, `lib:single:${t.id}`)"
                @context-menu="openContextMenu($event, 'library', 'single', t.id, t.id, t.name)"
              />
              <div v-if="visualTasks.length === 0" class="w-full py-3 text-center text-[11px] text-[var(--text-muted)]">
                暂无已保存的单次任务，请在左下「单次任务设置」保存
              </div>
            </template>

            <template v-else-if="libraryTab === 'daily'">
              <TaskBlockCard
                v-for="pw in dailyPlans"
                data-weekly-drag-source
                :key="pw.plan.id"
                :id="pw.plan.id"
                kind="daily"
                :name="pw.plan.name"
                :time-label="`${pw.plan.entries.length} 个时段`"
                :chain="dailyPlanChain(pw.plan)"
                :dragging="heldDrag?.payload.cardKey === `lib:daily:${pw.plan.id}`"
                @pick-up="pickUpCard($event, { source: 'library', kind: 'daily', id: pw.plan.id, name: pw.plan.name }, `lib:daily:${pw.plan.id}`)"
                @context-menu="openContextMenu($event, 'library', 'daily', pw.plan.id, pw.plan.id, pw.plan.name)"
              />
              <div v-if="dailyPlans.length === 0" class="w-full py-3 text-center text-[11px] text-[var(--text-muted)]">
                暂无日任务，请在右中「日任务排程」编排并保存
              </div>
            </template>

            <template v-else>
              <TaskBlockCard
                v-for="pw in weeklyPlans"
                :key="pw.plan.id"
                :id="pw.plan.id"
                kind="weekly"
                :name="pw.plan.name"
                :time-label="`${pw.plan.entries.length} 天排程`"
                :chain="weeklyPlanChain(pw.plan)"
                :dragging="heldDrag?.payload.cardKey === `lib:weekly:${pw.plan.id}`"
                @pick-up="pickUpCard($event, { source: 'library', kind: 'weekly', id: pw.plan.id, name: pw.plan.name }, `lib:weekly:${pw.plan.id}`)"
                @context-menu="openContextMenu($event, 'library', 'weekly', pw.plan.id, pw.plan.id, pw.plan.name)"
              />
              <div v-if="weeklyPlans.length === 0" class="w-full py-3 text-center text-[11px] text-[var(--text-muted)]">
                暂无周任务，请在右下「周任务排程」编排并保存
              </div>
            </template>
          </div>
        </section>
      </div>
    </div>

    <div ref="plansEl" data-drop-layer class="ez-tasks-plans sticky z-10 flex shrink-0 flex-col">
      <div
        ref="splitContainerEl"
        class="flex w-full flex-auto flex-col gap-4 p-4 lg:flex-row lg:items-stretch lg:gap-0"
      >
      <!-- Left: 单次任务设置 + Collapsible Gear Parameter Drawer -->
      <div
        class="flex shrink-0 flex-col gap-3 lg:flex-row lg:items-start"
        :style="effectiveLeftStyle"
      >
        <section
          data-drop-zone="single-editor"
          class="ez-card flex min-w-0 w-full flex-col p-3.5 transition-colors lg:flex-1"
          :class="{ 'ez-drop-active': singleDropActive }"
        >
          <div class="mb-2.5 flex items-center justify-between gap-2">
            <div class="flex items-center gap-1.5">
              <h3 class="text-sm font-bold text-[var(--text-primary)]">单次任务设置</h3>
              <button
                type="button"
                data-weekly-drag-source
                aria-label="拖动当前单次任务"
                class="editor-grip"
                @pointerdown.stop="startEntryPointerDrag($event, 'single', 'editor:single')"
              >
                <span v-for="dot in 10" :key="dot" />
              </button>
            </div>
            <div class="flex items-center gap-1">
              <button
                type="button"
                title="--dry-run 预检当前草稿"
                class="ez-press cursor-pointer rounded-md border border-[var(--border-subtle)] px-2 py-0.5 text-[10px] font-medium text-[var(--text-secondary)] hover:text-[var(--success)]"
                @click="runSingleDryRun"
              >
                <CheckCircle2 class="inline h-3 w-3" /> 预检
              </button>
              <button
                v-if="singleEditingName.trim()"
                type="button"
                class="cursor-pointer rounded-md px-1.5 py-0.5 text-[10px] text-[var(--text-muted)] hover:text-[var(--text-primary)]"
                @click="resetSingleEditor"
              >
                新建
              </button>
            </div>
          </div>

          <ChecklistEditor
            v-model:steps="singleSteps"
            v-model:post-action="singlePostAction"
            :schemas="appState.schemas"
            :selected-step-id="selectedStepId"
            :param-open="paramPanelOpen"
            :show-post-action="true"
            @select-step="toggleStepGear"
            @reset-defaults="resetSingleEditor"
          >
            <template #footer-actions>
              <label class="mb-2.5 block space-y-1 text-[11px] text-[var(--text-muted)]">
                <span>名称</span>
                <input
                  v-model="singleEditingName"
                  type="text"
                  placeholder="新任务"
                  class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
                />
              </label>
              <p v-if="singleWarning" role="alert" class="mb-2 rounded-lg bg-[var(--warning-soft)] px-2.5 py-1.5 text-[11px] font-medium text-[var(--warning)]">
                {{ singleWarning }}
              </p>
              <div class="flex items-center gap-2">
                <div class="flex-1">
                  <IosTimePicker
                    v-model="singleTime"
                    :saved-once="singleTimeSaved"
                    placeholder="时间设置"
                    @save="(val) => { singleTime = val; singleTimeSaved = true }"
                  />
                </div>
                <button
                  ref="singleSaveBtnEl"
                  type="button"
                  class="ez-press cursor-pointer rounded-[var(--radius-control)] border border-[var(--border-strong)] bg-[var(--bg-surface-hover)] px-3 py-2 text-xs font-semibold text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
                  :disabled="savingSingle"
                  @click="saveSingle"
                >
                  保存任务
                </button>
              </div>
            </template>
          </ChecklistEditor>

          <!-- Dry-run preview -->
          <div v-if="dryRunPreview" class="mt-2.5 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] p-2">
            <div class="flex items-center justify-between text-[10px] font-semibold" :class="dryRunPreview.ok ? 'text-[var(--success)]' : 'text-[var(--danger)]'">
              <span>{{ dryRunPreview.ok ? '预检通过' : '预检失败' }}</span>
              <button type="button" class="cursor-pointer" @click="dryRunPreview = null"><X class="h-3 w-3" /></button>
            </div>
            <pre class="mt-1 max-h-32 overflow-auto font-mono text-[10px] text-[var(--text-muted)]">{{ dryRunPreview.text }}</pre>
          </div>
        </section>

        <!-- Collapsible Parameter Config Drawer (hidden by default; gear click slides open!) -->
        <Transition name="ios-slide-right">
          <section v-if="paramPanelOpen && selectedStep && selectedDef" class="ez-card min-w-0 flex-1 p-4">
            <SchemaForm
              :definition="selectedDef"
              :params="selectedStep.params"
              @update="(k, v) => selectedStep && (selectedStep.params = { ...selectedStep.params, [k]: v })"
            />
          </section>
        </Transition>
      </div>

      <!-- Draggable Vertical Shadow Splitter (drag to resize Left vs Right workspace ratio) -->
      <div
        title="拖动调整左右容器占比"
        class="group relative mx-2 hidden w-3 shrink-0 cursor-col-resize select-none items-center justify-center lg:flex"
        @pointerdown="startSplitResize"
      >
        <div
          class="h-full w-[3px] rounded-full transition-colors duration-200"
          :class="
            resizingSplit
              ? 'bg-[var(--accent)] shadow-[0_0_12px_var(--accent-soft)]'
              : 'bg-gradient-to-b from-transparent via-[var(--border-strong)] to-transparent shadow-[0_0_10px_rgba(0,0,0,0.14)] group-hover:via-[var(--accent)]'
          "
        />
        <div
          class="pointer-events-none absolute top-1/2 h-10 w-1.5 -translate-y-1/2 rounded-full transition-colors"
          :class="
            resizingSplit
              ? 'bg-[var(--accent)]'
              : 'bg-[var(--border-strong)]/80 group-hover:bg-[var(--accent)]'
          "
        />
      </div>

      <!-- Right: Stacked 日任务排程 (Top) + 周任务排程 (Bottom) -->
      <div class="flex min-w-0 flex-1 flex-col gap-4">
        <!-- ==================== 日任务排程 (75% Left Flow | 25% Right 日设置) ==================== -->
        <section class="ez-card grid grid-cols-1 divide-y divide-[var(--border-subtle)] md:grid-cols-12 md:divide-x md:divide-y-0">
          <!-- Left 75% (9/12): Daily Flow Composer -->
          <div
            data-drop-zone="daily-composer"
            class="flex flex-col gap-3 p-4 transition-colors md:col-span-9"
            :class="{ 'ez-drop-active': dailyDropActive }"
          >
            <div class="flex items-center justify-between gap-2">
              <h3 class="text-sm font-bold text-[var(--text-primary)]">日任务排程</h3>
              <button
                type="button"
                data-weekly-drag-source
                aria-label="拖动当前日任务"
                class="editor-grip"
                @pointerdown.stop="startEntryPointerDrag($event, 'daily', 'editor:daily')"
              >
                <span v-for="dot in 10" :key="dot" />
              </button>
            </div>

            <!-- Horizontal Sequential Flow: 任务三 → 任务二 → 任务三 -->
            <div class="flex min-h-[112px] flex-wrap items-center gap-2 rounded-xl border border-dashed border-[var(--border-strong)] bg-[var(--bg-surface-subtle)]/60 p-3">
              <div v-if="dailyEntries.length === 0 && !dailyDropActive" class="w-full py-5 text-center text-xs text-[var(--text-muted)]">
                按住右上角「可用任务 → 单次」卡片拖放到此编排每日顺序（也可拖入已有日任务载入修改）
              </div>

              <template v-for="(entry, idx) in dailyEntries" :key="entry.id">
                <div
                  v-if="dailyDropActive && heldDrag?.hoverInsertIndex === idx && (heldDrag?.payload.kind === 'single' || heldDrag?.payload.source === 'daily-composer')"
                  class="ez-snap-placeholder flex h-[66px] w-[132px] items-center justify-center text-[11px] font-semibold text-[var(--accent)]"
                >
                  松手放到此处
                </div>

                <div
                  data-reorder-item
                  :data-landing-id="entry.id"
                  class="group/dailyentry relative flex cursor-grab touch-none select-none flex-col items-center gap-1 rounded-xl border border-[var(--block-single)] bg-[var(--block-single-soft)] px-3 py-2 transition-[opacity,transform,box-shadow] duration-150 active:cursor-grabbing hover:shadow-sm"
                  :class="[
                    landingItemId === entry.id ? 'opacity-0' : heldDrag?.payload.cardKey === `daily:${entry.id}` ? 'scale-[0.95] opacity-35' : 'opacity-100',
                    settledItemId === entry.id ? 'ez-land-pulse' : '',
                  ]"
                  @pointerdown="
                    startEntryPointerDrag(
                      $event,
                      { source: 'daily-composer', placedId: entry.id, kind: 'single', id: entry.taskId || entry.id, name: taskNameById(entry.taskId), localTime: entry.localTime || '00:00', index: idx },
                      `daily:${entry.id}`,
                      entry.localTime || '00:00',
                    )
                  "
                >
                  <button
                    type="button"
                    title="移除该项"
                    aria-label="移除该项"
                    class="ez-no-drag absolute -top-1.5 -right-1.5 z-10 flex h-4 w-4 cursor-pointer items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[10px] leading-none text-[var(--text-muted)] opacity-0 shadow-xs transition group-hover/dailyentry:opacity-100 focus-visible:opacity-100 hover:border-[var(--danger)] hover:text-[var(--danger)]"
                    @pointerdown.stop
                    @click.stop="dailyEntries.splice(idx, 1); dailyConflictHint = validateDailyTimes()"
                  >
                    ×
                  </button>
                  <div class="flex w-full items-center justify-between gap-2">
                    <span class="max-w-[110px] truncate text-xs font-bold text-[var(--text-primary)]">
                      {{ taskNameById(entry.taskId) }}
                    </span>
                  </div>
                  <IosTimePicker
                    :model-value="entry.localTime || '00:00'"
                    :saved-once="true"
                    compact
                    @save="updateDailyEntryTime(entry.id, $event)"
                  />
                </div>

                <span
                  v-if="idx < dailyEntries.length - 1"
                  class="inline-flex items-center px-0.5"
                  title="执行流向"
                >
                  <FlowArrowIcon />
                </span>
              </template>

              <div
                v-if="dailyDropActive && (heldDrag?.hoverInsertIndex === -1 || (heldDrag?.hoverInsertIndex ?? 0) >= dailyEntries.length) && (heldDrag?.payload.kind === 'single' || heldDrag?.payload.source === 'daily-composer')"
                class="ez-snap-placeholder flex h-[66px] w-[132px] items-center justify-center text-[11px] font-semibold text-[var(--accent)]"
              >
                松手吸附到此
              </div>
            </div>

            <!-- Gentle Conflict Guidance (no forced popup; points out exact adjustment direction!) -->
            <p v-if="dailyConflictHint" class="rounded-lg bg-[var(--warning-soft)] px-3 py-2 text-xs font-medium text-[var(--warning)]">
              {{ dailyConflictHint }}
            </p>
          </div>

          <!-- Right 25% (3/12): 日设置 -->
          <div class="flex flex-col justify-between gap-3 p-4 md:col-span-3">
            <div class="space-y-2.5">
              <div class="text-xs font-bold text-[var(--text-secondary)]">日设置</div>
              <div class="space-y-1">
                <label class="text-[11px] text-[var(--text-muted)]">日任务名称</label>
                <input
                  v-model="dailyEditingName"
                  @input="dailyConflictHint = validateDailyTimes()"
                  type="text"
                  placeholder="新任务"
                  class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
                />
              </div>
              <!-- Reserved slot for future daily settings -->
              <div class="rounded-lg border border-dashed border-[var(--border-subtle)] px-2.5 py-3 text-center text-[10px] text-[var(--text-muted)]">
                更多日设置预留区
              </div>
            </div>

            <div class="flex gap-1.5">
              <button
                ref="dailySaveBtnEl"
                type="button"
                class="ez-press flex-1 cursor-pointer rounded-lg bg-[var(--block-daily)] py-2 text-xs font-bold text-white hover:opacity-95"
                :disabled="savingPlan.daily"
                @click="saveEditorPlan('daily')"
              >
                保存
              </button>
              <button
                v-if="dailyEntries.length > 0 || dailyEditingName.trim()"
                type="button"
                class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] px-2.5 py-2 text-xs text-[var(--text-secondary)]"
                @click="dailyEditingName = ''; dailyEntries = []; dailyConflictHint = ''"
              >
                清空
              </button>
            </div>
          </div>
        </section>

        <!-- ==================== 周任务排程 (75% Left Flow + Hybrid Insertion | 25% Right 周设置) ==================== -->
        <section class="ez-card grid grid-cols-1 divide-y divide-[var(--border-subtle)] md:grid-cols-12 md:divide-x md:divide-y-0">
          <!-- Left 75% (9/12): Weekly Flow Composer -->
          <div
            data-drop-zone="weekly-composer"
            class="flex flex-col gap-3 p-4 transition-colors md:col-span-9"
            :class="{ 'ez-drop-active': weeklyDropActive }"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex items-center gap-2">
                <h3 class="text-sm font-bold text-[var(--text-primary)]">周任务排程</h3>
              </div>
              <button
                type="button"
                data-weekly-drag-source
                aria-label="拖动当前周任务"
                class="editor-grip"
                @pointerdown.stop="startEntryPointerDrag($event, 'weekly', 'editor:weekly')"
              >
                <span v-for="dot in 10" :key="dot" />
              </button>
            </div>

            <div class="flex min-h-[124px] flex-wrap items-start gap-2 rounded-xl border border-dashed border-[var(--border-strong)] bg-[var(--bg-surface-subtle)]/60 p-3">
              <div v-if="weeklyEntries.length === 0 && !weeklyDropActive" class="w-full py-6 text-center text-xs text-[var(--text-muted)]">
                按住右上角「日任务」或「单次任务」卡片拖放到此混编周计划（也可拖入已有周任务载入修改）
              </div>

              <template v-for="(entry, idx) in weeklyEntries" :key="entry.id">
                <div
                  v-if="weeklyDropActive && heldDrag?.hoverInsertIndex === idx && (heldDrag?.payload.kind === 'daily' || heldDrag?.payload.kind === 'single' || heldDrag?.payload.source === 'weekly-composer')"
                  class="ez-snap-placeholder flex h-[66px] w-[144px] items-center justify-center text-[11px] font-semibold text-[var(--accent)]"
                >
                  松手放到此处
                </div>

                <div
                  data-reorder-item
                  :data-weekly-entry-id="entry.id"
                  :data-landing-id="entry.id"
                  class="group/wkentry relative min-w-[152px] cursor-grab touch-none select-none rounded-xl border p-2.5 transition-all duration-200 active:cursor-grabbing hover:shadow-sm"
                  :class="[
                    hoverInsertTargetId === entry.id ? 'opacity-70 ring-2 ring-[var(--accent)] scale-[1.02]' : '',
                    forbiddenTargetId === entry.id ? 'ez-drop-forbidden' : '',
                    landingItemId === entry.id ? 'opacity-0' : heldDrag?.payload.cardKey === `weekly:${entry.id}` ? 'scale-[0.95] opacity-35' : '',
                    settledItemId === entry.id ? 'ez-land-pulse' : '',
                  ]"
                  :style="hybridGradientStyle(entry)"
                  @pointerdown="
                    startEntryPointerDrag(
                      $event,
                      {
                        source: 'weekly-composer',
                        placedId: entry.id,
                        kind: entry.dailyPlanId ? 'daily' : 'single',
                        id: entry.dailyPlanId || entry.taskId || entry.id,
                        name: entry.dailyPlanId
                          ? entry.override?.displayName || dailyPlanById(entry.dailyPlanId)?.name || '日任务'
                          : entry.override?.displayName || taskNameById(entry.taskId),
                        localTime: entry.localTime || '08:00',
                        override: cloneOverride(entry.override),
                        index: idx,
                      },
                      `weekly:${entry.id}`,
                      WEEKDAY_LABELS[entry.weekday ?? 0],
                    )
                  "
                >
                  <button
                    type="button"
                    title="移除该项"
                    aria-label="移除该项"
                    class="ez-no-drag absolute -top-1.5 -right-1.5 z-10 flex h-4 w-4 cursor-pointer items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[10px] leading-none text-[var(--text-muted)] opacity-0 shadow-xs transition group-hover/wkentry:opacity-100 focus-visible:opacity-100 hover:border-[var(--danger)] hover:text-[var(--danger)]"
                    @pointerdown.stop
                    @click.stop="weeklyEntries.splice(idx, 1)"
                  >
                    ×
                  </button>
                  <div class="flex items-center justify-between gap-2">
                    <span class="max-w-[128px] truncate text-xs font-bold text-[var(--text-primary)]">
                      {{
                        entry.dailyPlanId
                          ? entry.override?.displayName || dailyPlanById(entry.dailyPlanId)?.name || '日任务'
                          : entry.override?.displayName || taskNameById(entry.taskId)
                      }}
                    </span>
                  </div>

                  <div class="mt-1.5 flex items-center gap-1.5">
                    <IosSelect
                      :model-value="entry.weekday ?? 1"
                      :options="WEEKDAY_OPTIONS"
                      compact
                      @update:model-value="(w) => updateWeeklyEntryWeekday(entry, Number(w))"
                    />

                    <IosTimePicker
                      v-if="!isDailyFormattedEntry(entry)"
                      :model-value="entry.localTime || '08:00'"
                      :saved-once="true"
                      compact
                      @save="(t) => updateWeeklyEntryTime(entry, t)"
                    />

                    <button
                      v-if="isDailyFormattedEntry(entry)"
                      type="button"
                      class="ez-no-drag cursor-pointer rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-0.5 text-[10.5px] font-semibold text-[var(--text-secondary)] shadow-2xs hover:border-[var(--accent)] hover:text-[var(--accent)]"
                      @click="expandedDailyEntryId = expandedDailyEntryId === entry.id ? '' : entry.id"
                    >
                      {{
                        expandedDailyEntryId === entry.id
                          ? '收起'
                          : entry.dailyPlanId
                            ? `展开${entry.override?.insertedTasks?.length ? `(+${entry.override.insertedTasks.length})` : ''}`
                            : `日格式 (${1 + (entry.override?.compositeTasks?.length ?? 0)})`
                      }}
                    </button>
                  </div>

                  <!-- Unified iOS Vertical Expansion for DailyTask AND Daily-formatted Single+Single composite block -->
                  <div
                    class="ez-grid-expand mt-1.5"
                    :class="{ 'is-open': expandedDailyEntryId === entry.id }"
                  >
                    <div class="space-y-1 border-t border-[var(--border-subtle)] pt-1.5">
                      <div
                        v-for="slot in expandedDailySlots(entry)"
                        :key="slot.id"
                        class="flex cursor-grab touch-none items-center justify-between gap-1.5 rounded-md border px-2 py-1 text-[10.5px] transition-[opacity,transform] duration-150 active:cursor-grabbing"
                        @pointerdown.stop="pressWeeklySlot($event, entry, slot)"
                        :class="[
                          slot.kind === 'daily-base'
                            ? 'border-[var(--block-daily)]/45 bg-[var(--block-daily-soft)] text-[var(--text-primary)]'
                            : 'border-[var(--block-single)]/45 bg-[var(--block-single-soft)] text-[var(--text-primary)]',
                          heldDrag?.payload.cardKey === `weekly-slot:${entry.id}:${slot.id}`
                            ? 'scale-[0.97] border-dashed border-[var(--accent)]/60 opacity-30'
                            : '',
                        ]"
                      >
                        <IosTimePicker
                          v-if="slot.editable"
                          :model-value="slot.time"
                          :saved-once="true"
                          compact
                          @save="updateExpandedSlotTime(entry, slot, $event)"
                        />
                        <span v-else class="font-mono">{{ slot.time }}</span>
                        <span class="min-w-0 flex-1 truncate font-medium">
                          {{ slot.name }}
                          <span
                            v-if="slot.overridden"
                            title="仅对当前日任务实例生效的时间微调"
                            class="ml-1 inline-block h-1.5 w-1.5 rounded-full bg-[var(--accent)] align-middle"
                          />
                        </span>
                        <button
                          v-if="slot.removable"
                          type="button"
                          title="从当前日任务移除此单次任务（不影响模板）"
                          class="ez-no-drag cursor-pointer text-[var(--danger)]"
                          @click.stop="removeExpandedSlot(entry, slot)"
                        >
                          ×
                        </button>
                      </div>
                      <div class="text-center text-[9.5px] text-[var(--accent)]">
                        {{ entry.dailyPlanId ? '松手即可将单次任务插入此日任务' : '松手即可合体为日格式单次任务块' }}
                      </div>
                    </div>
                  </div>
                </div>

                <span
                  v-if="idx < weeklyEntries.length - 1"
                  class="flex shrink-0 self-center items-center px-0.5"
                  title="周排程流程箭头"
                >
                  <FlowArrowIcon />
                </span>
              </template>

              <div
                v-if="weeklyDropActive && (heldDrag?.hoverInsertIndex === -1 || (heldDrag?.hoverInsertIndex ?? 0) >= weeklyEntries.length) && (heldDrag?.payload.kind === 'daily' || heldDrag?.payload.kind === 'single' || heldDrag?.payload.source === 'weekly-composer')"
                class="ez-snap-placeholder flex h-[66px] w-[144px] items-center justify-center text-[11px] font-semibold text-[var(--accent)]"
              >
                松手吸附到此
              </div>
            </div>

            <p v-if="weeklyConflictHint" class="rounded-lg bg-[var(--warning-soft)] px-3 py-2 text-xs font-medium text-[var(--warning)]">
              {{ weeklyConflictHint }}
            </p>
          </div>

          <!-- Right 25% (3/12): 周设置 -->
          <div class="flex flex-col justify-between gap-3 p-4 md:col-span-3">
            <div class="space-y-2.5">
              <div class="text-xs font-bold text-[var(--text-secondary)]">周设置</div>
              <div class="space-y-1">
                <label class="text-[11px] text-[var(--text-muted)]">周任务名称</label>
                <input
                  v-model="weeklyEditingName"
                  @input="weeklyConflictHint = ''"
                  type="text"
                  placeholder="新任务"
                  class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs text-[var(--text-primary)] outline-none focus:border-[var(--accent)]"
                />
              </div>
              <div class="rounded-lg border border-dashed border-[var(--border-subtle)] px-2.5 py-3 text-center text-[10px] text-[var(--text-muted)]">
                更多周设置预留区
              </div>
            </div>

            <div class="flex gap-1.5">
              <button
                ref="weeklySaveBtnEl"
                type="button"
                class="ez-press flex-1 cursor-pointer rounded-lg bg-[var(--block-weekly)] py-2 text-xs font-bold text-white hover:opacity-95"
                :disabled="savingPlan.weekly"
                @click="saveEditorPlan('weekly')"
              >
                保存
              </button>
              <button
                v-if="weeklyEntries.length > 0 || weeklyEditingName.trim()"
                type="button"
                class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] px-2.5 py-2 text-xs text-[var(--text-secondary)]"
                @click="weeklyEditingName = ''; weeklyEntries = []; weeklyConflictHint = ''; expandedDailyEntryId = ''"
              >
                清空
              </button>
            </div>
          </div>
        </section>
      </div>
      </div>
    </div>

    <button
      ref="handleEl"
      type="button"
      data-drop-layer
      class="ez-tasks-handle sticky z-[21] flex shrink-0 cursor-pointer items-center justify-center gap-2 border-t border-[var(--border-strong)] bg-[var(--bg-canvas)] text-xs font-semibold text-[var(--text-secondary)] hover:text-[var(--accent)]"
      aria-controls="date-schedule"
      :aria-label="sheetRaised ? '返回日 / 周任务排程' : '展开 90 天日期排班'"
      @click="toggleSheet"
    >
      <span>{{ sheetRaised ? '日 / 周任务排程' : '日期排班 · 90 天' }}</span>
      <ArrowDown class="h-4 w-4 transition-transform duration-300" :class="{ 'rotate-180': sheetRaised }" />
    </button>
    <div
      id="date-schedule"
      ref="sheetEl"
      data-drop-layer
      class="ez-tasks-sheet relative z-20 shrink-0 bg-[var(--bg-canvas)]"
    >
      <DateScheduleSection
        ref="dateSectionRef"
        :edge-at="edgeAt"
        :active-drag-kind="heldDrag?.phase === 'holding' ? heldDrag.payload.kind : ''"
        :active-drag-source="heldDrag?.phase === 'holding' ? heldDrag.payload.source : ''"
        :dragging-card-key="heldDrag?.payload.cardKey ?? ''"
        @press-entry="pressBoardEntry"
        @press-slot="pressDateSlot"
        @press-weekly-day="pressWeeklyDay"
        @pick-up-temp="pickUpTempDateSchedule"
      />
    </div>

    <!-- Centered Exclusive Window Confirmation Modal for Manual Run -->
    <Transition name="ios-pop">
      <div
        v-if="manualExclusiveConfirm"
        class="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4 backdrop-blur-[2px]"
        @click.self="manualExclusiveConfirm = null"
      >
        <div class="ez-card w-full max-w-sm space-y-4 p-5" style="box-shadow: var(--shadow-popover)">
          <h3 class="text-sm font-bold text-[var(--warning)]">日期排班独占期提示</h3>
          <p class="text-xs leading-relaxed text-[var(--text-secondary)]">
            当前正处于「{{ appState.overview?.exclusiveWindow?.blockName || '日期排班' }}」独占执行期，仍要强制立即执行单次任务「{{ manualExclusiveConfirm.name }}」吗？
          </p>
          <div class="flex justify-end gap-2">
            <button
              type="button"
              class="cursor-pointer rounded-lg border border-[var(--border-subtle)] px-3 py-1.5 text-xs text-[var(--text-secondary)]"
              @click="manualExclusiveConfirm = null"
            >
              取消
            </button>
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg bg-[var(--warning)] px-4 py-1.5 text-xs font-semibold text-white"
              @click="runManualSingleTask(manualExclusiveConfirm.taskId, manualExclusiveConfirm.name, true)"
            >
              仍要强制执行
            </button>
          </div>
        </div>
      </div>
    </Transition>

    <!-- Floating iOS Context Menu (Right-click / Mobile Long-Press) -->
    <ContextMenu
      :visible="ctxMenu.visible"
      :x="ctxMenu.x"
      :y="ctxMenu.y"
      :items="ctxMenuItems"
      @select="handleContextSelect"
      @close="ctxMenu.visible = false"
    />

    <!-- Apple-style Physical Hand-Held Drag Card Overlay (follows pointer at 120fps, magnetically snaps on drop) -->
    <Teleport to="body">
      <!-- iOS Floating Same-Name Overwrite Confirmation Popover (anchored above Save button) -->
      <Transition name="ios-pop">
        <div
          v-if="overwriteConfirm"
          ref="overwritePopoverEl"
          role="dialog"
          aria-modal="false"
          aria-label="确认修改原有任务"
          class="ez-card fixed z-[9992] w-64 max-w-[calc(100vw-16px)] space-y-2.5 p-3"
          :style="{
            left: `${overwritePopoverPos.left}px`,
            top: `${overwritePopoverPos.top}px`,
            transformOrigin: overwritePopoverPos.opensUp ? 'bottom center' : 'top center',
            boxShadow: 'var(--shadow-popover)',
          }"
          @pointerdown.stop
        >
          <p class="text-xs leading-relaxed font-semibold break-all text-[var(--text-primary)]">
            是否确认修改原有{{ templateLabels[overwriteConfirm.kind] }}任务「{{ overwriteConfirm.targetName }}」？
          </p>
          <div class="grid grid-cols-2 gap-2">
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg py-1.5 text-xs font-bold text-white shadow-xs hover:opacity-95"
              :class="
                overwriteConfirm.kind === 'daily'
                  ? 'bg-[var(--block-daily)]'
                  : overwriteConfirm.kind === 'weekly'
                    ? 'bg-[var(--block-weekly)]'
                    : 'bg-[var(--accent)]'
              "
              @click="confirmOverwriteSave"
            >
              是
            </button>
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-hover)] py-1.5 text-xs font-semibold text-[var(--text-secondary)] hover:text-[var(--text-primary)]"
              @click="closeOverwriteConfirm"
            >
              否
            </button>
          </div>
        </div>
      </Transition>

      <Transition name="ios-pop">
        <dialog
          v-if="pendingDelete"
          ref="deleteDialog"
          aria-labelledby="delete-template-title"
          aria-describedby="delete-template-message"
          class="fixed inset-0 m-auto w-full max-w-none bg-transparent p-4 backdrop:bg-black/45 backdrop:backdrop-blur-[2px]"
          @cancel.prevent="cancelTemplateDelete"
          @click.self="cancelTemplateDelete"
        >
          <div class="ez-card mx-auto w-full max-w-sm space-y-4 p-5" style="box-shadow: var(--shadow-popover)">
            <h3 id="delete-template-title" class="flex items-center gap-2 text-sm font-bold text-[var(--text-primary)]">
              <span class="rounded-full bg-[var(--danger-soft)] p-2 text-[var(--danger)]">
                <Trash2 class="h-4 w-4" />
              </span>
              删除模板
            </h3>
            <p id="delete-template-message" class="text-sm leading-relaxed break-all text-[var(--text-secondary)]">
              是否确定删除{{ templateLabels[pendingDelete.kind] }}任务：{{ pendingDelete.name }}，此操作不可撤销
            </p>
            <p v-if="pendingDelete.error" role="alert" class="rounded-lg bg-[var(--danger-soft)] px-3 py-2 text-xs break-all text-[var(--danger)]">
              {{ pendingDelete.error }}
            </p>
            <div class="flex justify-end gap-2">
              <button
                type="button"
                autofocus
                class="ez-press cursor-pointer rounded-lg bg-[var(--bg-surface-hover)] px-4 py-2 text-xs font-semibold text-[var(--text-primary)] disabled:opacity-50"
                :disabled="deletingTemplate"
                @click="cancelTemplateDelete"
              >取消</button>
              <button
                type="button"
                class="ez-press cursor-pointer rounded-lg bg-[var(--danger)] px-4 py-2 text-xs font-semibold text-white shadow-sm disabled:opacity-50"
                :disabled="deletingTemplate"
                @click="confirmTemplateDelete"
              >{{ deletingTemplate ? '删除中…' : '确认删除' }}</button>
            </div>
          </div>
        </dialog>
      </Transition>

      <div
        v-if="heldDrag?.phase === 'holding' || trimDrag"
        aria-hidden="true"
        class="pointer-events-none fixed bottom-0 z-[9500] flex flex-col items-center justify-around overflow-hidden backdrop-blur-[2px] transition-colors duration-200"
        :class="edgeActive ? 'bg-red-500/25 text-red-500' : 'bg-slate-500/15 text-slate-400'"
        :style="{
          left: `${edgeBounds.left}px`,
          top: `${edgeBounds.top}px`,
          width: `${edgeBounds.width}px`,
          maskImage: 'linear-gradient(to right, black, #000c 45%, transparent)',
        }"
      >
        <Trash2
          v-for="n in 12"
          :key="n"
          class="ez-trash-tile h-6 w-6"
          :style="{ animationDelay: `${n * 130}ms` }"
        />
      </div>

      <div
        v-if="heldDrag"
        ref="heldCardEl"
        class="ez-held-card flex flex-col justify-between rounded-xl border px-2.5 py-2"
        :class="{
          'is-snapping': heldDrag.phase === 'snapping',
          'is-returning': heldDrag.phase === 'returning',
          'editor-return': heldDrag.phase === 'returning' && heldDrag.payload.source === 'editor',
        }"
        :style="heldOverlayStyle"
      >
        <div class="truncate text-xs font-bold text-[var(--text-primary)]">
          {{ heldDrag.payload.name }}
        </div>
        <div class="flex items-center justify-between gap-1">
          <span class="inline-block truncate rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)]/85 px-1.5 py-0.5 font-mono text-[10px] font-medium text-[var(--text-secondary)]">
            {{ heldDrag.timeLabel }}
          </span>
          <span class="text-[9.5px] font-semibold uppercase tracking-wide text-[var(--text-muted)]">
            {{
              heldDrag.payload.kind === 'single'
                ? '单次'
                : heldDrag.payload.kind === 'daily'
                  ? '日'
                  : heldDrag.payload.kind === 'weekly'
                    ? '周'
                    : '日期排班'
            }}
          </span>
        </div>
      </div>
      <div
        v-if="heldDrag?.phase === 'holding' && heldDrag.statusText"
        class="pointer-events-none fixed z-[9999] -translate-x-1/2 rounded-full px-2.5 py-0.5 text-[10.5px] font-semibold whitespace-nowrap shadow-md"
        :style="dragHintStyle"
        :class="
          heldDrag.statusBadge === 'forbidden' || libraryTrashActive || (heldDrag.hoverZone === 'edge-left' && heldDrag.statusBadge === 'ok')
            ? 'bg-[var(--danger)] text-white'
            : heldDrag.statusBadge === 'ok'
              ? 'bg-[var(--accent)] text-[var(--accent-fg)]'
              : 'bg-[var(--bg-surface)] text-[var(--text-secondary)]'
        "
      >
        {{ heldDrag.statusText }}
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.editor-grip {
  display: grid;
  grid-template-columns: repeat(5, 4px);
  gap: 4px;
  padding: 7px 10px;
  border-radius: 8px;
  cursor: grab;
  touch-action: none;
  user-select: none;
  color: var(--text-muted);
  transition: background-color 150ms;
}
.editor-grip:hover {
  background: var(--bg-surface-hover);
}
.editor-grip:active {
  cursor: grabbing;
}
.editor-grip span {
  width: 4px;
  height: 4px;
  border-radius: 50%;
  background: currentColor;
  opacity: 0.6;
}
.ez-held-card.editor-return {
  transition-property: transform, opacity, box-shadow, width, height;
  opacity: 0;
}
</style>
