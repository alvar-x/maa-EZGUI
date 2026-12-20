<script setup lang="ts">
import { computed, onActivated, onDeactivated, onMounted, ref, watch } from 'vue'
import {
  AlertCircle,
  Calendar,
  Check,
  ChevronDown,
  Clock,
  RefreshCw,
  Trash2,
  X,
} from 'lucide-vue-next'
import { api } from '@/api/client'
import { appState, clearFailedSnapshotWrites, materializeSnapshots, planById, refreshPRTSEvents, refreshTasksAndPlans, showToast, taskById } from '@/core/state'
import {
  WEEKDAY_LABELS,
  type CollapsedChainNode,
  type DateScheduleEntry,
  type DateScheduleInstance,
  type InsertedTaskSlot,
  type Plan,
  type PlanEntry,
  type PlanEntryOverride,
  type PRTSColor,
  type PRTSEvent,
  type SequenceBlockKind,
} from '@/core/types'
import IosTimePicker from '@/components/IosTimePicker.vue'
import IosSelect from '@/components/IosSelect.vue'
import EzCheckbox from '@/components/EzCheckbox.vue'
import TaskBlockCard, { type PickUpEvent } from '@/components/TaskBlockCard.vue'

const props = defineProps<{
  edgeAt: (x: number, y: number) => string
  activeDragKind: SequenceBlockKind | ''
  activeDragSource: string
  draggingCardKey: string
}>()

export interface WeeklyDayDragPayload {
  entryId: string
  date: string
  kind: 'single' | 'daily'
  templateId: string
  name: string
  localTime?: string
  timeLabel: string
  override?: PlanEntryOverride
  snapshot?: Plan
}

const emit = defineEmits<{
  (e: 'press-entry', ev: PointerEvent, entry: DateScheduleEntry, name: string): void
  (e: 'press-slot', ev: PointerEvent, payload: { entryId: string; date: string; slot: DaySlot }, remove?: () => void): void
  (e: 'press-weekly-day', ev: PointerEvent, payload: WeeklyDayDragPayload, remove: () => void): void
  (e: 'pick-up-temp', payload: { ev: PickUpEvent; instance: DateScheduleInstance }): void
}>()

// ==================== Calendar Date Utilities (90-Day Window from Today) ====================
function toDateStr(d: Date): string {
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

function parseDateStr(s: string): Date {
  const [y, m, d] = s.split('-').map(Number)
  return new Date(y, (m || 1) - 1, d || 1)
}

function addDays(dateStr: string, days: number): string {
  const d = parseDateStr(dateStr)
  d.setDate(d.getDate() + days)
  return toDateStr(d)
}

function weekdayOf(dateStr: string): number {
  return parseDateStr(dateStr).getDay() // 0=Sun..6=Sat
}

function mondayFirstIndex(wd: number): number {
  return wd === 0 ? 6 : wd - 1 // 0=Mon..6=Sun
}

const calendarClock = ref(Date.now())
let clockRefreshTimer: ReturnType<typeof setInterval> | null = null

function formatDateInTZ(ms: number, timeZone: string): string {
  try {
    const parts = new Intl.DateTimeFormat('en-CA', {
      timeZone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    }).formatToParts(new Date(ms))
    const y = parts.find((p) => p.type === 'year')?.value
    const m = parts.find((p) => p.type === 'month')?.value
    const d = parts.find((p) => p.type === 'day')?.value
    if (y && m && d) return `${y}-${m}-${d}`
  } catch {
    // fall back to local date if browser lacks tz data
  }
  return toDateStr(new Date(ms))
}

const todayStr = computed(() =>
  formatDateInTZ(calendarClock.value, appState.settings?.settings.timezone || 'Asia/Shanghai'),
)
const WINDOW_DAYS = 91 // Today through today + 90, inclusive.
const maxDateStr = computed(() => addDays(todayStr.value, WINDOW_DAYS - 1))

function refreshCalendarClock() {
  calendarClock.value = Date.now()
}

function isDateInWindow(dateStr: string): boolean {
  return dateStr >= todayStr.value && dateStr <= maxDateStr.value
}

// ==================== 2x2 Four-Month Calendar Data + PRTS Multi-Day Bars ====================
interface CalendarDayCell {
  dateStr: string
  dayNum: number
  inMonth: boolean
  enabled: boolean
  isToday: boolean
}

interface WeekEventBar {
  event: PRTSEvent
  startCol: number // 1..7
  spanCols: number // 1..7
  continuesLeft: boolean
  continuesRight: boolean
  lane: number
}

interface CalendarWeekRow {
  key: string
  days: Array<CalendarDayCell | null>
  bars: WeekEventBar[]
  laneCount: number
}

interface CalendarMonthCard {
  key: string
  year: number
  month: number // 1..12
  label: string
  weeks: CalendarWeekRow[]
}

const prtsEvents = computed<PRTSEvent[]>(() => appState.prtsFeed?.events ?? [])
const refreshingPRTS = ref(false)
const prtsDropdownOpen = ref(false)
const prtsDropdownRef = ref<HTMLElement | null>(null)
const prtsEventVisibilityOverride = ref<Record<string, boolean>>({})

function isDefaultVisiblePRTSEvent(ev: PRTSEvent): boolean {
  const title = ev.title || ''
  const lower = title.toLowerCase()
  if (title.includes('集成战略')) return false
  return (
    lower.includes('sidestory') ||
    title.includes('故事集') ||
    title.includes('支线故事') ||
    ev.category === 'vignette'
  )
}

function isPRTSEventVisible(ev: PRTSEvent): boolean {
  if (ev.id in prtsEventVisibilityOverride.value) {
    return prtsEventVisibilityOverride.value[ev.id]
  }
  return isDefaultVisiblePRTSEvent(ev)
}

function togglePRTSEventVisibility(ev: PRTSEvent) {
  prtsEventVisibilityOverride.value = {
    ...prtsEventVisibilityOverride.value,
    [ev.id]: !isPRTSEventVisible(ev),
  }
}

const visiblePrtsEvents = computed<PRTSEvent[]>(() => prtsEvents.value.filter(isPRTSEventVisible))

function onPRTSDropdownOutsideClick(ev: PointerEvent) {
  if (!prtsDropdownOpen.value) return
  const target = ev.target as Node | null
  if (prtsDropdownRef.value && target && prtsDropdownRef.value.contains(target)) return
  prtsDropdownOpen.value = false
}

async function handleRefreshPRTS() {
  refreshingPRTS.value = true
  try {
    const res = await refreshPRTSEvents(true)
    if (!res.ok) {
      showToast(res.error || 'PRTS 活动刷新失败', 'error')
    } else if (res.source === 'live') {
      showToast('已实时同步 PRTS 活动日历', 'success')
    } else if (res.source === 'cache') {
      showToast('PRTS 在线暂不可达，已回退至缓存活动', 'info')
    } else {
      showToast('当前离线或无缓存，已展示参考活动周期', 'info')
    }
  } finally {
    refreshingPRTS.value = false
  }
}

const fourMonths = computed<CalendarMonthCard[]>(() => {
  const now = parseDateStr(todayStr.value)
  const baseYear = now.getFullYear()
  const baseMonth = now.getMonth() // 0-based
  const months: CalendarMonthCard[] = []

  for (let offset = 0; offset < 4; offset++) {
    const first = new Date(baseYear, baseMonth + offset, 1)
    const year = first.getFullYear()
    const monthIdx = first.getMonth()
    const daysInMonth = new Date(year, monthIdx + 1, 0).getDate()
    const leadingBlanks = mondayFirstIndex(first.getDay())

    const flat: Array<CalendarDayCell | null> = []
    for (let i = 0; i < leadingBlanks; i++) flat.push(null)
    for (let day = 1; day <= daysInMonth; day++) {
      const ds = `${year}-${String(monthIdx + 1).padStart(2, '0')}-${String(day).padStart(2, '0')}`
      flat.push({
        dateStr: ds,
        dayNum: day,
        inMonth: true,
        enabled: isDateInWindow(ds),
        isToday: ds === todayStr.value,
      })
    }
    while (flat.length % 7 !== 0) flat.push(null)

    const weeks: CalendarWeekRow[] = []
    for (let w = 0; w < flat.length; w += 7) {
      const slice = flat.slice(w, w + 7)
      // Compute week boundaries for actual non-null dates in this month row
      const firstCellIdx = slice.findIndex((c) => c !== null)
      let lastCellIdx = -1
      for (let i = 6; i >= 0; i--) {
        if (slice[i] !== null) {
          lastCellIdx = i
          break
        }
      }
      const weekBars: WeekEventBar[] = []
      const laneEndCols: number[] = []

      if (firstCellIdx >= 0 && lastCellIdx >= 0) {
        const weekStartStr = slice[firstCellIdx]!.dateStr
        const weekEndStr = slice[lastCellIdx]!.dateStr

        for (const ev of visiblePrtsEvents.value) {
          if (ev.endDate < weekStartStr || ev.startDate > weekEndStr) continue
          let sCol = -1
          let eCol = -1
          for (let c = 0; c < 7; c++) {
            const cell = slice[c]
            if (!cell) continue
            if (cell.dateStr >= ev.startDate && cell.dateStr <= ev.endDate) {
              if (sCol === -1) sCol = c + 1
              eCol = c + 1
            }
          }
          if (sCol === -1 || eCol === -1) continue

          // Place into first available lane (cap at 3 lanes per week row for crisp density)
          let lane = laneEndCols.findIndex((endCol) => endCol < sCol)
          if (lane === -1) {
            if (laneEndCols.length >= 3) continue
            lane = laneEndCols.length
            laneEndCols.push(eCol)
          } else {
            laneEndCols[lane] = eCol
          }

          weekBars.push({
            event: ev,
            startCol: sCol,
            spanCols: eCol - sCol + 1,
            continuesLeft: ev.startDate < slice[sCol - 1]!.dateStr,
            continuesRight: ev.endDate > slice[eCol - 1]!.dateStr,
            lane,
          })
        }
      }

      weeks.push({
        key: `${year}-${monthIdx + 1}-w${w / 7}`,
        days: slice,
        bars: weekBars,
        laneCount: laneEndCols.length,
      })
    }

    months.push({
      key: `${year}-${monthIdx + 1}`,
      year,
      month: monthIdx + 1,
      label: `${year} 年 ${monthIdx + 1} 月`,
      weeks,
    })
  }
  return months
})

function prtsBarStyle(ev: PRTSEvent) {
  const map: Record<PRTSColor, { fg: string; soft: string }> = {
    blue: { fg: 'var(--prts-blue)', soft: 'var(--prts-blue-soft)' },
    amber: { fg: 'var(--prts-amber)', soft: 'var(--prts-amber-soft)' },
    emerald: { fg: 'var(--prts-emerald)', soft: 'var(--prts-emerald-soft)' },
    violet: { fg: 'var(--prts-violet)', soft: 'var(--prts-violet-soft)' },
    rose: { fg: 'var(--prts-rose)', soft: 'var(--prts-rose-soft)' },
    slate: { fg: 'var(--prts-slate)', soft: 'var(--prts-slate-soft)' },
  }
  const c = map[ev.color] ?? map.blue
  if (ev.status === 'planned') {
    return {
      color: c.fg,
      background: `color-mix(in srgb, ${c.soft} 55%, transparent)`,
      borderColor: c.fg,
      borderStyle: 'dashed',
    }
  }
  if (ev.status === 'ended') {
    return {
      color: 'var(--text-muted)',
      background: 'var(--bg-surface-hover)',
      borderColor: 'var(--border-subtle)',
      borderStyle: 'solid',
    }
  }
  return {
    color: c.fg,
    background: c.soft,
    borderColor: `color-mix(in srgb, ${c.fg} 65%, transparent)`,
    borderStyle: 'solid',
  }
}

// ==================== Click & Swipe Date Selection ====================
const selectedDates = ref<string[]>([])
const selectedSet = computed(() => new Set(selectedDates.value))

const draftVersion = ref(0)

function invalidateDraft() {
  draftVersion.value++
  tempBlock.value = null
}

onActivated(() => {
  refreshCalendarClock()
  clockRefreshTimer = setInterval(refreshCalendarClock, 60000)
  document.addEventListener('visibilitychange', onVisibilityChange)
  document.addEventListener('pointerdown', onPRTSDropdownOutsideClick)
})

// Preselect the next seven days only on first mount.
onMounted(() => {
  if (selectedDates.value.length === 0) {
    const initial: string[] = []
    for (let i = 0; i < 7; i++) {
      initial.push(addDays(todayStr.value, i))
    }
    selectedDates.value = initial
  }
  if (!appState.prtsFeed) {
    void refreshPRTSEvents(false)
  }
})

function onVisibilityChange() {
  if (!document.hidden) refreshCalendarClock()
}

const visitedSwipeDates = new Set<string>()
let swipePointerId: number | null = null
const swipingCalendar = ref(false)

// Normalize boundaries and gaps together, including after a calendar deselection.
function reconcileEntriesWithSelection() {
  entries.value = entries.value.filter((entry) => {
    const active = activeDatesOfEntry(entry)
    if (!active.length) {
      delete weeklyHistory.value[entry.id]
      if (openEntryId.value === entry.id) showPopover()
      return false
    }
    if (entry.kind === 'weekly' && active.length !== datesOfEntry(entry).length) {
      saveWeeklyEdit(entry)
      setWeeklyDates(entry, active)
      if (openEntryId.value === entry.id) syncWeeklyPopover(active)
    }
    return true
  })
}

function setWeeklyDates(entry: DateScheduleEntry, dates: string[]) {
  entry.date = dates[0]
  entry.endDate = dates[dates.length - 1]
  const active = new Set(dates)
  entry.removedDates = []
  for (let cur = entry.date, i = 0; cur <= entry.endDate && i < WINDOW_DAYS; cur = addDays(cur, 1), i++) {
    if (!active.has(cur)) entry.removedDates.push(cur)
  }
  for (const date of Object.keys(entry.dayOverrides ?? {})) {
    if (entry.dayOverrides && !active.has(date)) delete entry.dayOverrides[date]
  }
}

function setDateSelected(dateStr: string, add: boolean) {
  if (!isDateInWindow(dateStr)) return
  const has = selectedSet.value.has(dateStr)
  if (add && !has) {
    selectedDates.value = [...selectedDates.value, dateStr].sort()
    invalidateDraft()
  } else if (!add && has) {
    selectedDates.value = selectedDates.value.filter((d) => d !== dateStr)
    reconcileEntriesWithSelection()
    invalidateDraft()
  }
}

function onCalendarPointerDown(e: PointerEvent, cell: CalendarDayCell) {
  if (e.button !== 0 || !cell.enabled || swipePointerId !== null) return
  e.preventDefault()
  swipePointerId = e.pointerId
  visitedSwipeDates.add(cell.dateStr)
  swipingCalendar.value = true
  setDateSelected(cell.dateStr, !selectedSet.value.has(cell.dateStr))
  window.addEventListener('pointermove', onCalendarPointerMove)
  window.addEventListener('pointerup', onCalendarPointerUp)
  window.addEventListener('pointercancel', onCalendarPointerUp)
  window.addEventListener('blur', stopCalendarSwipe)
}

function onCalendarPointerMove(e: PointerEvent) {
  if (e.pointerId !== swipePointerId) return
  const el = document.elementFromPoint(e.clientX, e.clientY)?.closest<HTMLElement>('[data-cal-date]')
  const dateStr = el?.dataset.calDate
  if (dateStr && isDateInWindow(dateStr) && !visitedSwipeDates.has(dateStr)) {
    visitedSwipeDates.add(dateStr)
    setDateSelected(dateStr, !selectedSet.value.has(dateStr))
  }
}

function onCalendarPointerUp(e: PointerEvent) {
  if (e.pointerId !== swipePointerId) return
  stopCalendarSwipe()
}

function stopCalendarSwipe() {
  visitedSwipeDates.clear()
  swipePointerId = null
  swipingCalendar.value = false
  window.removeEventListener('pointermove', onCalendarPointerMove)
  window.removeEventListener('pointerup', onCalendarPointerUp)
  window.removeEventListener('pointercancel', onCalendarPointerUp)
  window.removeEventListener('blur', stopCalendarSwipe)
}

function selectEventRange(ev: PRTSEvent) {
  const next = new Set(selectedDates.value)
  let cur = ev.startDate < todayStr.value ? todayStr.value : ev.startDate
  const limit = ev.endDate > maxDateStr.value ? maxDateStr.value : ev.endDate
  let added = 0
  while (cur <= limit) {
    if (!next.has(cur)) {
      next.add(cur)
      added++
    }
    cur = addDays(cur, 1)
  }
  selectedDates.value = Array.from(next).sort()
  if (added > 0) invalidateDraft()
  showToast(
    added > 0 ? `已将活动「${ev.title}」的 ${added} 个日期加入排班` : `活动「${ev.title}」日期已在排班中`,
    'info',
  )
}

function appendNextDays(count: number) {
  const next = new Set<string>(selectedDates.value)
  const startDate =
    selectedDates.value.length > 0
      ? addDays(selectedDates.value[selectedDates.value.length - 1], 1)
      : todayStr.value
  let added = 0
  for (let i = 0; i < count; i++) {
    const ds = addDays(startDate, i)
    if (isDateInWindow(ds)) {
      if (!next.has(ds)) added++
      next.add(ds)
    }
  }
  if (added === 0 && selectedDates.value.length > 0) {
    showToast('已达到 90 天日历窗口上限', 'info')
    return
  }
  selectedDates.value = Array.from(next).sort()
  reconcileEntriesWithSelection()
  invalidateDraft()
}

function clearSelection() {
  selectedDates.value = []
  entries.value = []
  weeklyHistory.value = {}
  showPopover()
  invalidateDraft()
}

// ==================== Date Schedule Entries (Single / Daily / Weekly Spanning) ====================
const entries = ref<DateScheduleEntry[]>([])
const scheduleName = ref('日期排班')
const applyingDateSchedule = ref(false)
const tempBlock = ref<DateScheduleInstance | null>(null)
const dateConflictHint = ref('')

watch(scheduleName, () => {
  if (tempBlock.value) invalidateDraft()
})

function taskNameById(id?: string): string {
  if (!id) return '未命名'
  return taskById(id)?.name ?? id
}

function dailyPlanById(id?: string): Plan | undefined {
  if (!id) return undefined
  const plan = planById(id)
  return plan?.kind === 'daily' ? plan : undefined
}

function weeklyPlanById(id?: string): Plan | undefined {
  if (!id) return undefined
  const plan = planById(id)
  return plan?.kind === 'weekly' ? plan : undefined
}

function entryDisplayName(e: DateScheduleEntry): string {
  if (e.override?.displayName) return e.override.displayName
  if (e.kind === 'single') return taskNameById(e.taskId)
  if (e.kind === 'daily') return dailyPlanById(e.dailyPlanId)?.name ?? '日任务'
  return weeklyPlanById(e.weeklyPlanId)?.name ?? '周任务'
}

// Undo must also recover dates that have since been deselected in the calendar.
function datesOfEntry(e: DateScheduleEntry): string[] {
  if (!e.date) return []
  if (e.kind !== 'weekly') return [e.date]
  const end = e.endDate || addDays(e.date, 6)
  const removed = new Set(e.removedDates ?? [])
  const out: string[] = []
  let cur = e.date
  let guard = 0
  while (cur <= end && guard < WINDOW_DAYS) {
    if (!removed.has(cur)) out.push(cur)
    cur = addDays(cur, 1)
    guard++
  }
  return out
}

function activeDatesOfEntry(entry: DateScheduleEntry) {
  return datesOfEntry(entry).filter((date) => selectedSet.value.has(date))
}

const scheduledDateSet = computed(() => {
  const s = new Set<string>()
  for (const e of entries.value) {
    for (const d of activeDatesOfEntry(e)) s.add(d)
  }
  return s
})

function entryAtDate(dateStr: string): DateScheduleEntry | undefined {
  return entries.value.find((e) => activeDatesOfEntry(e).includes(dateStr))
}

function suggestNextFreeTime(used: Set<string>, startHHMM: string): string {
  const start = clockMinutes(startHHMM)
  for (const step of [5, 1]) {
    for (let offset = step; offset <= 1440; offset += step) {
      const candidate = formatClock((start + offset) % 1440)
      if (!used.has(candidate)) return candidate
    }
  }
  return ''
}

type BoardKind = NonNullable<DateScheduleEntry['kind']>
interface BoardDrag {
  source: string
  kind: SequenceBlockKind
  id: string
  name: string
  localTime?: string
  override?: PlanEntryOverride
  originEntryId?: string
  originDate?: string
  originSlotId?: string
  removeSlot?: () => void
}

interface BoardTarget {
  date: string
  entryId?: string
  day?: string
  insertAt?: number
  slotInsertAt?: number
  error?: string
  insidePanel?: boolean
}

const hover = ref<BoardTarget | null>(null)
const boardEl = ref<HTMLElement | null>(null)
let expandTimer: ReturnType<typeof setTimeout> | undefined
let pendingAnchor = ''

function clearBoardHover() {
  hover.value = null
  clearTimeout(expandTimer)
  pendingAnchor = ''
  stopDropScroll()
}

function dwellToExpand(key: string, expand: () => void) {
  if (pendingAnchor === key) return
  clearTimeout(expandTimer)
  pendingAnchor = key
  expandTimer = setTimeout(expand, 150)
}

function slotInsertionIndex(target: HTMLElement, clientY: number) {
  const list = target.querySelector<HTMLElement>('[data-slot-list]')
  if (!list) return
  const bounds = list.getBoundingClientRect()
  if (clientY < bounds.top || clientY > bounds.bottom) return
  const rows = list.querySelectorAll<HTMLElement>('[data-slot-row]')
  for (let i = 0; i < rows.length; i++) {
    const rect = rows[i].getBoundingClientRect()
    if (clientY < rect.top + rect.height / 2) return i
  }
  return rows.length
}

// Keep long spans reachable with a held pointer, including touch input.
let scrollFrame = 0
let scrollStep = 0
let scrollContainer: HTMLElement | null = null

function stopDropScroll() {
  cancelAnimationFrame(scrollFrame)
  scrollFrame = 0
  scrollContainer = null
}

function scrollDropEdge(target: HTMLElement, clientY: number) {
  const container = popoverEl.value?.contains(target)
    ? target.closest<HTMLElement>('[data-popover-list]')
    : boardEl.value
  if (container !== scrollContainer) stopDropScroll()
  if (!container) return
  const rect = container.getBoundingClientRect()
  const top = Math.max(rect.top, document.querySelector('.ez-tasks-handle')?.getBoundingClientRect().bottom ?? 0)
  const bottom = Math.min(rect.bottom, window.innerHeight)
  scrollStep = clientY < top + 24 ? -6 : clientY > bottom - 24 ? 6 : 0
  if (!scrollStep || scrollFrame) return
  scrollContainer = container
  function scroll() {
    scrollFrame = 0
    if (!scrollStep || !scrollContainer) return
    const before = scrollContainer.scrollTop
    scrollContainer.scrollTop += scrollStep
    if (before !== scrollContainer.scrollTop) scrollFrame = requestAnimationFrame(scroll)
  }
  scrollFrame = requestAnimationFrame(scroll)
}

function evaluateBoardDrop(target: HTMLElement, drag: BoardDrag, clientX: number, clientY: number) {
  const { dateEntryId, dateSlot, weeklyDayDrop, weeklyAppend, weeklyList, segmentStart } = target.dataset
  const entry = dateEntryId
    ? entries.value.find((e) => e.id === dateEntryId)
    : dateSlot ? entryAtDate(dateSlot) : undefined
  const moving = drag.source === 'date-board'
  const hit: BoardTarget = { date: dateSlot ?? '', entryId: entry?.id }
  let text = ''
  scrollDropEdge(target, clientY)
  const single = drag.kind === 'single' && !(moving && drag.id === entry?.id)
  if (entry && segmentStart && (single || drag.kind === 'daily')) {
    dwellToExpand(entry.id + segmentStart, () => showPopover(entry.id, segmentStart))
  } else if (single && entry && dateEntryId && dateSlot && entry.kind !== 'weekly') {
    dwellToExpand(entry.id, () => showPopover(entry.id, dateSlot))
  } else if (single && weeklyDayDrop && entry) {
    dwellToExpand(entry.id + '-day-' + weeklyDayDrop, () => { expandedDay.value = weeklyDayDrop })
  } else {
    clearTimeout(expandTimer)
    pendingAnchor = ''
  }
  if (single && popoverEl.value?.contains(target) && (weeklyDayDrop || entry?.kind !== 'weekly')) {
    hit.slotInsertAt = slotInsertionIndex(target, clientY)
  }

  const isSubMove =
    drag.source === 'date-slot-sub' ||
    drag.source === 'date-weekly-day' ||
    drag.source === 'weekly-slot' ||
    drag.source === 'daily-composer' ||
    drag.source === 'weekly-composer'
  if (drag.kind === 'weekly') {
    if (!dateSlot) hit.error = '请拖至起始日期节点或空槽'
    else text = `松手从 ${dateSlot.slice(5)} 起排入周任务`
  } else if (!entry) {
    text = isSubMove ? `松手移至 ${hit.date.slice(5)}` : `松手排入 ${hit.date.slice(5)}`
  } else if (moving && entry.id === drag.id) {
    hit.error = '请拖至其他日期'
  } else if (entry.kind === 'weekly') {
    const dates = activeDatesOfEntry(entry)
    hit.insidePanel = !dateSlot && !segmentStart
    if (weeklyList !== undefined) {
      // The gap itself accepts either kind as a new day.
      const rows = Array.from(target.querySelectorAll<HTMLElement>('[data-weekly-day-drop]'))
      const next = rows.findIndex((row) => row.getBoundingClientRect().top > clientY)
      hit.insertAt = next < 0 ? dates.length : next
    } else if (weeklyAppend !== undefined) {
      hit.insertAt = dates.length
    } else if (weeklyDayDrop && drag.kind === 'daily') {
      const rect = target.getBoundingClientRect()
      hit.insertAt = dates.indexOf(weeklyDayDrop) + Number(clientY >= rect.top + rect.height / 2)
    } else if (drag.kind === 'daily') {
      hit.insertAt = dateSlot ? dates.indexOf(dateSlot) + 1 : dates.length
    } else if (weeklyDayDrop || dateSlot) {
      hit.day = weeklyDayDrop || dateSlot
    } else if (segmentStart) {
      const rect = target.getBoundingClientRect()
      const span = Number(target.dataset.segmentSpan)
      const column = Math.min(span - 1, Math.max(0, Math.floor((clientX - rect.left) / rect.width * span)))
      hit.day = dates[dates.indexOf(segmentStart) + column]
    }
    const sameWeeklyDayDrag = drag.source === 'date-weekly-day' && entry.id === drag.originEntryId
    const origWeeklyIdx = sameWeeklyDayDrag && drag.originDate ? dates.indexOf(drag.originDate) : -1
    if (hit.day && dates.includes(hit.day)) {
      if (sameWeeklyDayDrag && hit.day === drag.originDate) {
        hit.slotInsertAt = undefined
        text = '松手返回原位'
      } else if (drag.source === 'date-slot-sub' && entry.id === drag.originEntryId && hit.day === drag.originDate) {
        const existing = dayDetails(entry, hit.day).slots
        const origIdx = existing.findIndex((s) => s.id === drag.originSlotId)
        if (hit.slotInsertAt === undefined || hit.slotInsertAt === origIdx || hit.slotInsertAt === origIdx + 1) {
          hit.slotInsertAt = undefined
          text = '松手返回原位'
        } else {
          text = '松手调整时段位置'
        }
      } else {
        text = isSubMove ? `松手移入 ${hit.day.slice(5)}` : `松手插入 ${hit.day.slice(5)}`
      }
    } else if (sameWeeklyDayDrag && hit.insertAt !== undefined && origWeeklyIdx >= 0) {
      if (hit.insertAt === origWeeklyIdx || hit.insertAt === origWeeklyIdx + 1) {
        text = '松手返回原位'
      } else {
        const destIdx = Math.max(0, Math.min(dates.length - 1, hit.insertAt > origWeeklyIdx ? hit.insertAt - 1 : hit.insertAt))
        text = `松手调整至 ${dates[destIdx].slice(5)}`
      }
    } else if (hit.insertAt === dates.length) text = isSubMove ? '松手移为新一天' : '松手追加新一天'
    else if (hit.insertAt !== undefined && dates[hit.insertAt]) {
      text = isSubMove ? `松手移至 ${dates[hit.insertAt].slice(5)} 前为新一天` : `松手在 ${dates[hit.insertAt].slice(5)} 前插入一天`
    } else hit.error = '目标日期已变化，请重新拖放'
  } else if (drag.kind === 'single') {
    if (drag.source === 'date-slot-sub' && entry.id === drag.originEntryId && entry.date === drag.originDate) {
      const existing = dayDetails(entry, entry.date!).slots
      const origIdx = existing.findIndex((s) => s.id === drag.originSlotId)
      if (hit.slotInsertAt === undefined || hit.slotInsertAt === origIdx || hit.slotInsertAt === origIdx + 1) {
        hit.slotInsertAt = undefined
        text = '松手返回原位'
      } else {
        text = '松手调整时段位置'
      }
    } else if (isSubMove) {
      text = entry.kind === 'daily' ? '松手移入日任务' : '松手移入合并'
    } else {
      text = entry.kind === 'daily' ? '松手插入日任务' : '松手合并单次任务'
    }
  } else if (moving) {
    text = '松手交换两个日期的任务'
  } else {
    hit.error = '日期已有任务，请选择空槽或拖入周任务'
  }
  hover.value = hit
  return { ok: !hit.error, text: hit.error || text }
}

function newBoardEntry(drag: BoardDrag, kind: BoardKind, date: string): DateScheduleEntry {
  const cloned = drag.override ? (JSON.parse(JSON.stringify(drag.override)) as DayDraft) : undefined
  const override: DayDraft = { ...(cloned ?? {}), displayName: cloned?.displayName || drag.name }
  if (kind === 'daily' && override.removedSlotIds?.length) {
    override.removedTemplateSlots = [...new Set([...(override.removedTemplateSlots ?? []), ...override.removedSlotIds])]
    delete override.removedSlotIds
  }
  if (override.insertedTasks?.length) {
    override.insertedTasks = override.insertedTasks.map((s) => ({ ...s, id: newSlotId() }))
  }
  if (override.compositeTasks?.length) {
    override.compositeTasks = override.compositeTasks.map((s) => ({ ...s, id: newSlotId() }))
  }
  const entry: DateScheduleEntry = {
    id: newSlotId(), kind, date, override,
  }
  if (kind === 'single') {
    entry.taskId = drag.id
    entry.localTime = drag.localTime || '08:00'
  } else if (kind === 'daily') {
    entry.dailyPlanId = drag.id
    updateColorRatio(entry)
  } else {
    entry.weeklyPlanId = drag.id
  }
  return entry
}

function newSlotId() {
  return `dse-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

function rejectDrop(reason: string) {
  showToast(reason, 'error')
  return ''
}

function includeDates(dates: string[]) {
  const missing = dates.filter((date) => !selectedSet.value.has(date))
  if (!missing.length) return ''
  selectedDates.value = [...selectedDates.value, ...missing].sort()
  return missing.length === 1 ? ` · 已自动选中 ${missing[0].slice(5)}` : ` · 已自动选中 ${missing.length} 天`
}

function remapDay(entry: DateScheduleEntry, from: string): PlanEntryOverride {
  const local = entry.dayOverrides?.[from] ?? {}
  return local.replaceBase ? local : { ...local, sourceWeekday: local.sourceWeekday ?? weekdayOf(from) }
}

function placeWeekly(entry: DateScheduleEntry, start: string, moving: boolean) {
  const dates: string[] = []
  const mapped: Record<string, PlanEntryOverride> = {}
  if (moving) {
    // Walk calendar offsets (not elapsed milliseconds) to preserve gaps across DST.
    const old = activeDatesOfEntry(entry)
    if (!old.length) return rejectDrop('周任务已没有可移动的日期')
    const active = new Set(old)
    for (let i = 0; i < WINDOW_DAYS; i++) {
      const from = addDays(old[0], i)
      if (from > old[old.length - 1]) break
      if (!active.has(from)) continue
      const to = addDays(start, i)
      dates.push(to)
      mapped[to] = remapDay(entry, from)
    }
  } else {
    // A fresh template starts with one week. Insertions can use the full window.
    for (let i = 0; i < WEEKDAY_LABELS.length; i++) {
      const date = addDays(start, i)
      if (!selectedSet.value.has(date)) break
      dates.push(date)
    }
  }
  if (!dates.length) return rejectDrop('请选择有效的起始日期')
  for (const date of dates) {
    if (!isDateInWindow(date)) return rejectDrop('移动后周任务将超出 90 天日历范围')
    const occupant = entryAtDate(date)
    if (occupant && occupant.id !== entry.id) return rejectDrop(`${date.slice(5)} 已有任务，无法放置周任务`)
  }
  if (moving) saveWeeklyEdit(entry)
  const added = includeDates(dates)
  entry.dayOverrides = mapped
  setWeeklyDates(entry, dates)
  if (!moving) entries.value.push(entry)
  if (openEntry.value?.id === entry.id) {
    expandedDay.value = ''
    showPopover(entry.id, start)
  }
  showToast(`周任务「${entryDisplayName(entry)}」已排入 ${dates.length} 天${added}`, 'success')
  return entry.id
}

// Legacy extras share one index space, as in ResolvePlanSlots.
function templateExtras(pe: PlanEntry) {
  return [...(pe.override?.insertedTasks ?? []), ...(pe.override?.compositeTasks ?? [])]
}

type DayDraft = PlanEntryOverride & { removedTemplateSlots?: string[] }
type SlotTone = 'weekly' | 'daily' | 'single'
interface DaySlot {
  id: string
  taskId: string
  time: string
  kind: 'base' | 'single' | 'template-extra' | 'insertedTasks' | 'compositeTasks'
  tone: SlotTone
  overridden: boolean
}

function dayOverride(entry: DateScheduleEntry, date: string): DayDraft {
  return entry.kind === 'weekly'
    ? ((entry.dayOverrides ??= {})[date] ??= {})
    : (entry.override ??= {})
}

// The popover, collision checks and weekly bar all use the same effective instance.
function dayDetails(entry: DateScheduleEntry, date: string) {
  const weekly = entry.kind === 'weekly'
  const local: DayDraft = (weekly ? entry.dayOverrides?.[date] : entry.override) ?? {}
  const names: string[] = []
  const slots: DaySlot[] = []
  function differsFromDefault(taskId: string, time: string) {
    return time !== (taskById(taskId)?.defaultLocalTime || '00:00')
  }
  function base(id: string, taskId: string, original = '00:00', kind: DaySlot['kind'] = 'base', tone: SlotTone = 'single') {
    if (local.removedTemplateSlots?.includes(id)) return
    const time = local.timeOverrides?.[id] || entry.override?.timeOverrides?.[id] || original
    slots.push({ id, taskId, time, kind, tone, overridden: time !== original })
  }
  function daily(id: string, tone: SlotTone, override?: PlanEntryOverride) {
    const plan = dailyPlanById(id)
    const before = slots.length
    for (const child of plan?.entries ?? []) {
      if (child.taskId && !override?.removedSlotIds?.includes(child.id)) {
        base(child.id, child.taskId, override?.timeOverrides?.[child.id] || child.localTime, 'base', tone)
      }
    }
    if (slots.length > before) names.push(override?.displayName || plan?.name || '日任务')
  }
  let weeklyBaseCount = 0
  if (weekly && !local.replaceBase) {
    const wd = local.sourceWeekday ?? weekdayOf(date)
    for (const pe of weeklyPlanById(entry.weeklyPlanId)?.entries ?? []) {
      if (pe.weekday !== wd) continue
      if (pe.dailyPlanId) daily(pe.dailyPlanId, 'weekly', pe.override)
      else if (pe.taskId && !local.removedTemplateSlots?.includes(pe.id)) {
        names.push(pe.override?.displayName || taskNameById(pe.taskId))
        base(pe.id, pe.taskId, pe.localTime, 'base', 'weekly')
      }
      templateExtras(pe).forEach((extra, i) => {
        const id = extra.id || `${pe.id}-extra-${i}`
        if (local.removedTemplateSlots?.includes(id)) return
        names.push(taskNameById(extra.taskId))
        base(id, extra.taskId, extra.localTime, 'template-extra', 'weekly')
      })
    }
    weeklyBaseCount = slots.length
  }
  if (weekly && local.dailyPlanId) daily(local.dailyPlanId, 'daily', { displayName: local.displayName })
  if (entry.kind === 'daily' && entry.dailyPlanId) daily(entry.dailyPlanId, 'daily')
  if (entry.kind === 'single' && entry.taskId) {
    const time = entry.localTime || '08:00'
    slots.push({ id: entry.id, taskId: entry.taskId, time, kind: 'single', tone: 'single', overridden: differsFromDefault(entry.taskId, time) })
  }
  let localExtraCount = 0
  for (const kind of ['insertedTasks', 'compositeTasks'] as const) {
    for (const extra of local[kind] ?? []) {
      names.push(taskNameById(extra.taskId))
      slots.push({
        id: extra.id, taskId: extra.taskId, time: extra.localTime, kind, tone: 'single',
        overridden: differsFromDefault(extra.taskId, extra.localTime),
      })
      localExtraCount++
    }
  }
  slots.sort((a, b) => a.time.localeCompare(b.time))
  const weeklyRowStyle =
    weekly && !local.replaceBase && weeklyBaseCount > 0 && localExtraCount > 0
      ? {
          borderColor: 'var(--block-weekly)',
          background: `linear-gradient(110deg, var(--block-weekly-soft) 0% ${Math.round((weeklyBaseCount / (weeklyBaseCount + localExtraCount)) * 100)}%, var(--block-single-soft) ${Math.round((weeklyBaseCount / (weeklyBaseCount + localExtraCount)) * 100)}% 100%)`,
        }
      : cardStyle('weekly')
  return {
    date, names, slots,
    style: local.replaceBase ? cardStyle(local.dailyPlanId ? 'daily' : 'single', local.dailyPlanId, local) : weeklyRowStyle,
  }
}

function updateSlotTime(entry: DateScheduleEntry, date: string, slot: DaySlot, time: string) {
  if (time === slot.time) return
  saveWeeklyEdit(entry)
  const local = dayOverride(entry, date)
  if (slot.kind === 'single') entry.localTime = time
  else if (slot.kind === 'base' || slot.kind === 'template-extra') {
    (local.timeOverrides ??= {})[slot.id] = time
  } else {
    const extra = local[slot.kind]?.find((s) => s.id === slot.id)
    if (extra) extra.localTime = time
  }
  invalidateDraft()
}

function pressDateSlot(event: PointerEvent, entry: DateScheduleEntry, date: string, slot: DaySlot) {
  emit('press-slot', event, { entryId: entry.id, date, slot }, () => removeSlot(entry, date, slot))
}

function removeSlot(entry: DateScheduleEntry, date: string, slot: DaySlot, opts?: { skipHistory?: boolean }) {
  if (slot.kind === 'single') {
    // Keep all siblings when the original single is dragged out of a composite.
    const next = entry.override?.compositeTasks?.shift() ?? entry.override?.insertedTasks?.shift()
    if (!next) return deleteEntry(entry.id)
    entry.taskId = next.taskId
    entry.localTime = next.localTime
    if (entry.override) entry.override.displayName = taskNameById(next.taskId)
    invalidateDraft()
    return
  }
  if (!opts?.skipHistory) saveWeeklyEdit(entry)
  const local = dayOverride(entry, date)
  if (slot.kind === 'base' || slot.kind === 'template-extra') {
    (local.removedTemplateSlots ??= []).push(slot.id)
    delete local.timeOverrides?.[slot.id]
  } else if (slot.kind === 'insertedTasks' || slot.kind === 'compositeTasks') {
    local[slot.kind] = local[slot.kind]?.filter((s) => s.id !== slot.id)
  }
  if (!dayDetails(entry, date).slots.length) {
    if (entry.kind !== 'weekly') return deleteEntry(entry.id)
    // A rest day stays selectable, accepts insertions and can be undone.
    entry.dayOverrides![date] = { replaceBase: true }
  } else if (entry.kind === 'daily') updateColorRatio(entry)
  invalidateDraft()
}

function updateColorRatio(entry: DateScheduleEntry) {
  const count = entry.override?.insertedTasks?.length ?? 0
  const total = dayDetails(entry, entry.date!).slots.length
  entry.colorRatio = total ? count / total : 0
}

function normalizedEntry(entry: DateScheduleEntry) {
  const copy = JSON.parse(JSON.stringify(entry)) as DateScheduleEntry
  // Keep inherited slots attached to their plan so the server can remap
  // their IDs together with time edits when it snapshots the plan.
  function normalize(day?: DayDraft) {
    if (!day?.removedTemplateSlots?.length) return
    day.removedSlotIds = [...new Set([...(day.removedSlotIds ?? []), ...day.removedTemplateSlots])]
    delete day.removedTemplateSlots
  }
  normalize(copy.override)
  const week = weeklyPlanById(copy.weeklyPlanId)
  for (const [date, day] of Object.entries<DayDraft>(copy.dayOverrides ?? {})) {
    // A local week is posted separately before its calendar. Its nested daily
    // classes receive new slot IDs in that earlier transaction, so preserve
    // edited inherited slots by sending the exact day visible in the editor.
    if (week?.revision === 0 && !day.replaceBase &&
        (day.removedTemplateSlots?.length || Object.keys(day.timeOverrides ?? {}).length)) {
      const insertedTasks = dayDetails(entry, date).slots.map(({ id, taskId, time }) => ({ id, taskId, localTime: time }))
      copy.dayOverrides![date] = { replaceBase: true, insertedTasks }
    } else {
      normalize(day)
    }
  }
  return copy
}

function extractWeeklyDayPlanEntries(
  entry: DateScheduleEntry,
  date: string,
  recordSlotTime: (wd: number, t: string) => void = () => {},
): PlanEntry[] {
  const wd = weekdayOf(date)
  const local: DayDraft | undefined = entry.dayOverrides?.[date]
  const details = dayDetails(entry, date)
  if (details.slots.length === 0) return []
  const result: PlanEntry[] = []

  const pushSingleOrComposite = (list: Array<{ taskId: string; localTime: string }>) => {
    if (list.length === 0) return
    const sorted = [...list].sort((a, b) => a.localTime.localeCompare(b.localTime))
    for (const s of sorted) recordSlotTime(wd, s.localTime)
    const [first, ...rest] = sorted
    result.push({
      id: newSlotId(),
      planId: '',
      position: result.length,
      weekday: wd,
      taskId: first.taskId,
      localTime: first.localTime,
      ...(rest.length
        ? {
            override: {
              displayName: taskNameById(first.taskId),
              compositeTasks: rest.map((s) => ({ id: newSlotId(), taskId: s.taskId, localTime: s.localTime })),
            },
          }
        : {}),
    })
  }

  if (local?.replaceBase) {
    if (local.dailyPlanId) {
      const dp = dailyPlanById(local.dailyPlanId)
      const removedIds = (local.removedTemplateSlots ?? []).filter((id) => dp?.entries.some((d) => d.id === id))
      const timeOverrides: Record<string, string> = {}
      for (const d of dp?.entries ?? []) {
        if (removedIds.includes(d.id)) continue
        const t = local.timeOverrides?.[d.id] || d.localTime || '00:00'
        if (local.timeOverrides?.[d.id]) timeOverrides[d.id] = t
        recordSlotTime(wd, t)
      }
      const insertedTasks = [
        ...(local.insertedTasks ?? []),
        ...(local.compositeTasks ?? []),
      ].map((s) => {
        recordSlotTime(wd, s.localTime)
        return { id: newSlotId(), taskId: s.taskId, localTime: s.localTime }
      })
      const ov: PlanEntryOverride = {}
      if (local.displayName) ov.displayName = local.displayName
      if (removedIds.length) ov.removedSlotIds = removedIds
      if (Object.keys(timeOverrides).length) ov.timeOverrides = timeOverrides
      if (insertedTasks.length) ov.insertedTasks = insertedTasks
      result.push({
        id: newSlotId(),
        planId: '',
        position: result.length,
        weekday: wd,
        dailyPlanId: local.dailyPlanId,
        ...(Object.keys(ov).length ? { override: ov } : {}),
      })
    } else {
      pushSingleOrComposite(details.slots.map((s) => ({ taskId: s.taskId, localTime: s.time })))
    }
    return result
  }

  const srcWd = local?.sourceWeekday ?? wd
  const tplEntries = (weeklyPlanById(entry.weeklyPlanId)?.entries ?? []).filter((pe) => pe.weekday === srcWd)
  let consumedLocalExtras = false
  const takeLocalExtras = () => {
    if (consumedLocalExtras) return []
    consumedLocalExtras = true
    return [...(local?.insertedTasks ?? []), ...(local?.compositeTasks ?? [])].map((s) => ({
      taskId: s.taskId,
      localTime: s.localTime,
    }))
  }

  for (const pe of tplEntries) {
    if (pe.dailyPlanId) {
      const dp = dailyPlanById(pe.dailyPlanId)
      const removedSet = new Set<string>([
        ...(pe.override?.removedSlotIds ?? []),
        ...(local?.removedTemplateSlots ?? []),
      ])
      const removedIds = (dp?.entries ?? []).filter((d) => removedSet.has(d.id)).map((d) => d.id)
      const timeOverrides: Record<string, string> = {}
      let activeBaseCount = 0
      for (const d of dp?.entries ?? []) {
        if (removedSet.has(d.id)) continue
        activeBaseCount++
        const baseT = pe.override?.timeOverrides?.[d.id] || d.localTime || '00:00'
        const effT = local?.timeOverrides?.[d.id] || baseT
        if (effT !== (d.localTime || '00:00')) timeOverrides[d.id] = effT
        recordSlotTime(wd, effT)
      }
      const insertedTasks: InsertedTaskSlot[] = []
      templateExtras(pe).forEach((extra, i) => {
        const eid = extra.id || `${pe.id}-extra-${i}`
        if (removedSet.has(eid)) return
        const t = local?.timeOverrides?.[eid] || extra.localTime
        recordSlotTime(wd, t)
        insertedTasks.push({ id: newSlotId(), taskId: extra.taskId, localTime: t })
      })
      for (const extra of takeLocalExtras()) {
        recordSlotTime(wd, extra.localTime)
        insertedTasks.push({ id: newSlotId(), taskId: extra.taskId, localTime: extra.localTime })
      }
      if (activeBaseCount + insertedTasks.length > 0) {
        const ov: PlanEntryOverride = {}
        if (pe.override?.displayName) ov.displayName = pe.override.displayName
        if (removedIds.length) ov.removedSlotIds = removedIds
        if (Object.keys(timeOverrides).length) ov.timeOverrides = timeOverrides
        if (insertedTasks.length) ov.insertedTasks = insertedTasks
        result.push({
          id: newSlotId(),
          planId: '',
          position: result.length,
          weekday: wd,
          dailyPlanId: pe.dailyPlanId,
          ...(Object.keys(ov).length ? { override: ov } : {}),
        })
      }
    } else if (pe.taskId) {
      const list: Array<{ taskId: string; localTime: string }> = []
      if (!local?.removedTemplateSlots?.includes(pe.id)) {
        list.push({ taskId: pe.taskId, localTime: local?.timeOverrides?.[pe.id] || pe.localTime || '08:00' })
      }
      templateExtras(pe).forEach((extra, i) => {
        const eid = extra.id || `${pe.id}-extra-${i}`
        if (local?.removedTemplateSlots?.includes(eid)) return
        list.push({ taskId: extra.taskId, localTime: local?.timeOverrides?.[eid] || extra.localTime })
      })
      list.push(...takeLocalExtras())
      pushSingleOrComposite(list)
    }
  }
  const leftover = takeLocalExtras()
  if (leftover.length > 0) pushSingleOrComposite(leftover)
  return result
}

function extractWeeklyDayDragPayload(entry: DateScheduleEntry, date: string): WeeklyDayDragPayload | null {
  const details = dayDetails(entry, date)
  if (details.slots.length === 0) return null
  const dayEntries = extractWeeklyDayPlanEntries(entry, date)
  if (dayEntries.length === 1) {
    const pe = dayEntries[0]
    if (pe.dailyPlanId) {
      const name = pe.override?.displayName || dailyPlanById(pe.dailyPlanId)?.name || details.names[0] || '日任务'
      return {
        entryId: entry.id,
        date,
        kind: 'daily',
        templateId: pe.dailyPlanId,
        name,
        timeLabel: `${details.slots.length} 个时段`,
        override: pe.override,
      }
    }
    if (pe.taskId) {
      const name = pe.override?.displayName || taskNameById(pe.taskId)
      return {
        entryId: entry.id,
        date,
        kind: 'single',
        templateId: pe.taskId,
        name,
        localTime: pe.localTime || '08:00',
        timeLabel: pe.override?.compositeTasks?.length ? `${details.slots.length} 个时段` : (pe.localTime || '08:00'),
        override: pe.override,
      }
    }
  }
  const snapId = `eph-${newSlotId()}`
  const name = details.names.join(' · ') || '日任务'
  const snapshot: Plan = {
    id: snapId,
    name,
    kind: 'daily',
    ephemeral: true,
    revision: 0,
    updatedAt: Date.now(),
    entries: details.slots.map((s, position) => ({
      id: `entry-${newSlotId()}`,
      planId: '',
      position,
      taskId: s.taskId,
      localTime: s.time,
    })),
  }
  return {
    entryId: entry.id,
    date,
    kind: 'daily',
    templateId: snapId,
    name,
    timeLabel: `${details.slots.length} 个时段`,
    snapshot,
  }
}

function extractWeeklyPlanEntries(entryId: string): {
  entries: PlanEntry[]
  modified: boolean
  hasWeekdayTimeConflict: boolean
  activeDays: number
} | null {
  const entry = entries.value.find((e) => e.id === entryId && e.kind === 'weekly')
  if (!entry) return null
  const dates = activeDatesOfEntry(entry)
  const modified = Boolean(
    entry.removedDates?.length ||
    dates.length !== 7 ||
    Object.keys(entry.dayOverrides ?? {}).length > 0,
  )
  const result: PlanEntry[] = []
  const usedWeekdayTimes = new Set<string>()
  let hasWeekdayTimeConflict = false

  const recordSlotTime = (wd: number, t: string) => {
    const key = `${wd}@${t || '00:00'}`
    if (usedWeekdayTimes.has(key)) hasWeekdayTimeConflict = true
    usedWeekdayTimes.add(key)
  }

  for (const date of dates) {
    for (const pe of extractWeeklyDayPlanEntries(entry, date, recordSlotTime)) {
      pe.position = result.length
      result.push(pe)
    }
  }

  return { entries: result, modified, hasWeekdayTimeConflict, activeDays: dates.length }
}

function singleSlots(entry: DateScheduleEntry): InsertedTaskSlot[] {
  return [
    { id: entry.id, taskId: entry.taskId!, localTime: entry.localTime || '08:00' },
    ...(entry.override?.compositeTasks ?? []),
    ...(entry.override?.insertedTasks ?? []),
  ]
}

function clockMinutes(time: string) {
  const [hour, minute] = time.split(':').map(Number)
  return hour * 60 + minute
}

function formatClock(minutes: number) {
  return `${String(Math.floor(minutes / 60)).padStart(2, '0')}:${String(minutes % 60).padStart(2, '0')}`
}

function timeBetween(prev: number, next: number, preferred: string) {
  const desired = clockMinutes(preferred)
  if (desired > prev && desired < next) return preferred
  if (next - prev <= 1) return ''
  const middle = (prev + next) / 2
  const aligned = Math.round(middle / 5) * 5
  return formatClock(aligned > prev && aligned < next ? aligned : Math.floor(middle))
}

function insertSingles(
  target: DateScheduleEntry,
  slots: InsertedTaskSlot[],
  day?: string,
  slotInsertAt?: number,
  movedEntry?: DateScheduleEntry,
) {
  const date = day ?? target.date
  if (!date) return rejectDrop('目标日期已变化，请重新拖放')
  const existing = dayDetails(target, date).slots
  if (slotInsertAt !== undefined && slotInsertAt > existing.length) return rejectDrop('时段已变化，请重新拖放')
  const used = new Set(existing.map((slot) => slot.time))
  const additions: InsertedTaskSlot[] = []
  let shifted = ''
  let prev = slotInsertAt ? clockMinutes(existing[slotInsertAt - 1].time) : -1
  const next = slotInsertAt !== undefined && existing[slotInsertAt]
    ? clockMinutes(existing[slotInsertAt].time)
    : 1440
  for (const slot of slots) {
    let localTime = slotInsertAt === undefined ? slot.localTime : timeBetween(prev, next, slot.localTime)
    if (!localTime || used.has(localTime)) {
      localTime = suggestNextFreeTime(used, slot.localTime)
      if (!localTime) return rejectDrop('当天没有空闲时段')
      shifted = ` · 目标时段已满，已调整至 ${localTime}`
    } else if (localTime !== slot.localTime && !shifted) {
      shifted = ` · 已按插入位置调整至 ${localTime}`
    }
    prev = clockMinutes(localTime)
    used.add(localTime)
    additions.push({ ...slot, localTime })
  }
  saveWeeklyEdit(target, movedEntry)
  const override = dayOverride(target, date)
  if (target.kind === 'single') {
    (override.compositeTasks ??= []).push(...additions)
  } else {
    (override.insertedTasks ??= []).push(...additions)
    if (target.kind === 'daily') updateColorRatio(target)
  }
  showToast(`已向${day?.slice(5) ?? entryDisplayName(target)}插入 ${slots.length} 个单次任务${shifted}`, 'success')
  return day ? dayLandingId(target, day) : target.id
}

function dayLandingId(entry: DateScheduleEntry, date: string) {
  return `${entry.id}-day-${date}`
}

function insertWeeklyDay(entry: DateScheduleEntry, index: number, incoming: DateScheduleEntry) {
  const dates = activeDatesOfEntry(entry)
  const nextDate = addDays(dates[dates.length - 1], 1)
  if (!isDateInWindow(nextDate)) return rejectDrop('无法新增一天，已到 90 天日历范围末尾')
  const occupant = entryAtDate(nextDate)
  if (occupant && occupant.id !== incoming.id) return rejectDrop(`${nextDate.slice(5)} 已有任务，请先移开该任务再插入`)
  saveWeeklyEdit(entry, entries.value.includes(incoming) ? incoming : undefined)
  const added = includeDates([nextDate])
  dates.push(nextDate)
  const overrides = (entry.dayOverrides ??= {})
  // Shift right to left so reads always see the original day, including its prior sourceWeekday.
  for (let i = dates.length - 1; i > index; i--) {
    overrides[dates[i]] = remapDay(entry, dates[i - 1])
  }
  overrides[dates[index]] = incoming.kind === 'daily'
    ? { ...incoming.override, replaceBase: true, dailyPlanId: incoming.dailyPlanId }
    : { replaceBase: true, insertedTasks: singleSlots(incoming) }
  entry.endDate = nextDate
  expandedDay.value = ''
  showToast(`已插入 ${dates[index].slice(5)}，周任务共 ${dates.length} 天${added}`, 'success')
  return dayLandingId(entry, dates[index])
}

function reorderWeeklyDay(entry: DateScheduleEntry, fromIdx: number, insertAt: number) {
  const dates = activeDatesOfEntry(entry)
  if (fromIdx < 0 || fromIdx >= dates.length) return ''
  const toIdx = Math.max(0, Math.min(dates.length - 1, insertAt > fromIdx ? insertAt - 1 : insertAt))
  if (toIdx === fromIdx) return ''
  saveWeeklyEdit(entry)
  const snapshots = dates.map((d) => remapDay(entry, d))
  const [moved] = snapshots.splice(fromIdx, 1)
  snapshots.splice(toIdx, 0, moved)
  entry.dayOverrides = Object.fromEntries(dates.map((d, i) => [d, snapshots[i]]))
  if (expandedDay.value === dates[fromIdx]) expandedDay.value = dates[toIdx]
  invalidateDraft()
  showToast(`已将 ${dates[fromIdx].slice(5)} 的任务移至 ${dates[toIdx].slice(5)}`, 'success')
  return dayLandingId(entry, dates[toIdx])
}

function handleBoardDrop(drag: BoardDrag) {
  const hit = hover.value
  clearBoardHover()
  if (!hit || drag.kind === 'date_schedule') return ''
  if (hit.error) return rejectDrop(hit.error)
  const moving = drag.source === 'date-board'
  const isDateSubMove = drag.source === 'date-slot-sub'
  const isWeeklyDayMove = drag.source === 'date-weekly-day'
  const isSubMove = isDateSubMove || isWeeklyDayMove || drag.source === 'weekly-slot'
  const target = entries.value.find((e) => e.id === hit.entryId)
  if (hit.entryId && !target) return ''

  // Reordering or returning a weekly day row inside its own weekly bar.
  if (isWeeklyDayMove && target?.kind === 'weekly' && target.id === drag.originEntryId && drag.originDate) {
    const dates = activeDatesOfEntry(target)
    const fromIdx = dates.indexOf(drag.originDate)
    if (hit.insertAt !== undefined) {
      if (fromIdx < 0 || hit.insertAt === fromIdx || hit.insertAt === fromIdx + 1) return ''
      return reorderWeeklyDay(target, fromIdx, hit.insertAt)
    }
    if (hit.day === drag.originDate) return ''
  }

  // Moving a sub-task within the exact same entry & day reorders its time in-place instead of duplicating.
  if (isDateSubMove && target && target.id === drag.originEntryId && hit.insertAt === undefined) {
    const targetDate = target.kind === 'weekly' ? hit.day : target.date
    if (targetDate && targetDate === drag.originDate) {
      const existing = dayDetails(target, targetDate).slots
      const origIdx = existing.findIndex((s) => s.id === drag.originSlotId)
      if (origIdx < 0 || hit.slotInsertAt === undefined || hit.slotInsertAt === origIdx || hit.slotInsertAt === origIdx + 1) {
        return ''
      }
      const origSlot = existing[origIdx]
      const others = existing.filter((s) => s.id !== drag.originSlotId)
      const adj = hit.slotInsertAt > origIdx ? hit.slotInsertAt - 1 : hit.slotInsertAt
      const prev = adj > 0 ? clockMinutes(others[adj - 1].time) : -1
      const next = adj < others.length ? clockMinutes(others[adj].time) : 1440
      const newTime = timeBetween(prev, next, origSlot.time)
      if (!newTime) return rejectDrop('相邻时段间隔不足，请点击时间按钮微调')
      updateSlotTime(target, targetDate, origSlot, newTime)
      dateConflictHint.value = ''
      showToast(`已调整时段至 ${newTime}`, 'success')
      return target.kind === 'weekly' ? dayLandingId(target, targetDate) : target.id
    }
  }

  const incoming = moving ? entries.value.find((e) => e.id === drag.id) : newBoardEntry(drag, drag.kind, hit.date)
  if (!incoming) return ''
  const sameWeekly = (isDateSubMove || isWeeklyDayMove) && target?.kind === 'weekly' && target.id === drag.originEntryId
  const origDayIdx = sameWeekly && drag.originDate ? activeDatesOfEntry(target).indexOf(drag.originDate) : -1

  let landing = ''
  if (drag.kind === 'weekly') {
    landing = placeWeekly(incoming, hit.date, moving)
  } else if (!target) {
    incoming.date = hit.date
    if (!moving) entries.value.push(incoming)
    landing = incoming.id
  } else if (target.kind === 'weekly' || drag.kind === 'single') {
    landing = hit.insertAt !== undefined
      ? insertWeeklyDay(target, hit.insertAt, incoming)
      : insertSingles(target, singleSlots(incoming), hit.day, hit.slotInsertAt, moving ? incoming : undefined)
    // Commit the source removal only after the destination accepted the entire card.
    if (landing && moving) entries.value = entries.value.filter((e) => e.id !== incoming.id)
    if (landing && target.kind === 'weekly' && !hit.insidePanel) {
      landing = target.id
    }
  } else if (moving) {
    const oldDate = incoming.date
    incoming.date = target.date
    target.date = oldDate
    landing = incoming.id
  }

  if (landing && isSubMove) {
    if (isWeeklyDayMove) {
      if (drag.originEntryId && drag.originDate) {
        removeDayFromWeekly(drag.originEntryId, drag.originDate, { skipHistory: sameWeekly })
      } else {
        drag.removeSlot?.()
      }
    } else if (isDateSubMove) {
      const originEntry = entries.value.find((e) => e.id === drag.originEntryId)
      if (originEntry && drag.originDate && drag.originSlotId) {
        const shiftedDate = sameWeekly && hit.insertAt !== undefined && origDayIdx >= 0 && hit.insertAt <= origDayIdx
          ? activeDatesOfEntry(originEntry)[origDayIdx + 1]
          : drag.originDate
        const actualDate = shiftedDate || drag.originDate
        const origSlot = dayDetails(originEntry, actualDate).slots.find((s) => s.id === drag.originSlotId)
        if (origSlot) {
          removeSlot(originEntry, actualDate, origSlot, { skipHistory: sameWeekly })
        } else {
          drag.removeSlot?.()
        }
      } else {
        drag.removeSlot?.()
      }
    } else {
      drag.removeSlot?.()
    }
  }

  if (landing) {
    dateConflictHint.value = ''
    invalidateDraft()
  }
  return landing
}

function cardStyle(kind: DateScheduleEntry['kind'], dailyPlanId?: string, override?: DayDraft) {
  if (kind === 'weekly') {
    return { borderColor: 'var(--block-weekly)', background: 'var(--block-weekly-soft)' }
  }
  if (kind === 'daily') {
    const insCnt = override?.insertedTasks?.length ?? 0
    if (insCnt > 0) {
      const removed = override?.removedTemplateSlots ?? []
      const baseCnt = dailyPlanById(dailyPlanId)?.entries.filter((slot) => !removed.includes(slot.id)).length ?? 0
      const dailyPct = Math.round((baseCnt / (baseCnt + insCnt)) * 100)
      return {
        borderColor: 'var(--block-daily)',
        background: `linear-gradient(110deg, var(--block-daily-soft) 0% ${dailyPct}%, var(--block-single-soft) ${dailyPct}% 100%)`,
      }
    }
    return { borderColor: 'var(--block-daily)', background: 'var(--block-daily-soft)' }
  }
  return { borderColor: 'var(--block-single)', background: 'var(--block-single-soft)' }
}

// ==================== Right-Hand Row Chunking (Date Nodes + Spanning Weekly Bars) ====================
const COLS_PER_ROW = 7

interface BoardBarSegment {
  key: string
  entry: DateScheduleEntry
  startCol: number // 1..COLS_PER_ROW
  spanCols: number
  continuesLeft: boolean
  continuesRight: boolean
  activeCount: number
  uniqueNames?: string[]
}

interface BoardRow {
  key: string
  dates: string[]
  segments: BoardBarSegment[]
  emptyCols: Array<{ col: number; dateStr: string }>
}

const boardRows = computed<BoardRow[]>(() => {
  const sorted = [...selectedDates.value].sort()
  const rows: BoardRow[] = []
  const weekly = entries.value.filter((e) => e.kind === 'weekly').map((entry) => {
    const dates = activeDatesOfEntry(entry)
    const uniqueNames = dates.length >= 2
      ? [...new Set(dates.flatMap((date) => dayDetails(entry, date).names))]
      : []
    return { entry, dates, activeSet: new Set(dates), uniqueNames }
  })

  for (let i = 0; i < sorted.length; i += COLS_PER_ROW) {
    const chunk = sorted.slice(i, i + COLS_PER_ROW)
    const segments: BoardBarSegment[] = []
    const occupied = new Set<number>()

    // 1. Place weekly spanning segments across contiguous runs in this row
    for (const { entry: e, dates: allActive, activeSet, uniqueNames } of weekly) {
      let c = 0
      while (c < chunk.length) {
        if (!activeSet.has(chunk[c])) {
          c++
          continue
        }
        const runStart = c
        while (c < chunk.length && activeSet.has(chunk[c])) {
          occupied.add(c)
          c++
        }
        const runEnd = c - 1
        segments.push({
          key: `${e.id}-${chunk[runStart]}-${chunk[runEnd]}`,
          entry: e,
          startCol: runStart + 1,
          spanCols: runEnd - runStart + 1,
          continuesLeft: allActive[0] < chunk[runStart],
          continuesRight: allActive[allActive.length - 1] > chunk[runEnd],
          activeCount: allActive.length,
          uniqueNames,
        })
      }
    }

    // 2. Place single / daily entries in their single column
    for (let c = 0; c < chunk.length; c++) {
      if (occupied.has(c)) continue
      const ds = chunk[c]
      const e = entries.value.find((x) => x.kind !== 'weekly' && x.date === ds)
      if (e) {
        occupied.add(c)
        segments.push({
          key: `${e.id}-${ds}`,
          entry: e,
          startCol: c + 1,
          spanCols: 1,
          continuesLeft: false,
          continuesRight: false,
          activeCount: 1,
        })
      }
    }

    const emptyCols: Array<{ col: number; dateStr: string }> = []
    for (let c = 0; c < chunk.length; c++) {
      if (!occupied.has(c)) {
        emptyCols.push({ col: c + 1, dateStr: chunk[c] })
      }
    }

    rows.push({
      key: `row-${chunk[0]}`,
      dates: chunk,
      segments,
      emptyCols,
    })
  }
  return rows
})

// One expanded panel follows its anchor date even when a long span is split across rows.
const openEntryId = ref('')
const weeklyAnchor = ref('')
const expandedDay = ref('')
const popoverEl = ref<HTMLElement | null>(null)
const openEntry = computed(() => entries.value.find((e) => e.id === openEntryId.value))
const isWeekly = computed(() => openEntry.value?.kind === 'weekly')
const popoverItems = computed(() => {
  const entry = openEntry.value
  return entry ? activeDatesOfEntry(entry).map((date) => dayDetails(entry, date)) : []
})

// Moving an existing board card into a week consumes that card. Undo restores both.
interface WeeklyEdit {
  entry: DateScheduleEntry
  movedEntry?: DateScheduleEntry
}
const weeklyHistory = ref<Record<string, WeeklyEdit[]>>({})
const canCompact = computed(() => {
  const entry = openEntry.value
  return entry?.kind === 'weekly' && hasDateGap(activeDatesOfEntry(entry))
})

function hasDateGap(dates: string[]) {
  return dates.some((date, i) => date !== addDays(dates[0], i))
}

function saveWeeklyEdit(entry: DateScheduleEntry, movedEntry?: DateScheduleEntry) {
  if (entry.kind !== 'weekly') return
  const history = (weeklyHistory.value[entry.id] ??= [])
  history.push(JSON.parse(JSON.stringify({ entry, movedEntry })))
  if (history.length > 30) history.shift()
}

function checkWeeklyDates(id: string, dates: string[]) {
  const occupied = new Set(entries.value.filter((e) => e.id !== id).flatMap(datesOfEntry))
  for (const date of dates) {
    if (!isDateInWindow(date)) return rejectDrop('目标日期超出 90 天日历范围')
    if (occupied.has(date)) return rejectDrop(`${date.slice(5)} 已有其他任务，请先移开再试`)
  }
  return dates.length > 0
}

function syncWeeklyPopover(dates: string[]) {
  if (!dates.includes(weeklyAnchor.value)) weeklyAnchor.value = dates[0] ?? ''
  if (!dates.includes(expandedDay.value)) expandedDay.value = ''
}

function compactWeeklyDates(entry: DateScheduleEntry) {
  const dates = activeDatesOfEntry(entry)
  if (!hasDateGap(dates)) return showToast('当前日期已连续', 'info')
  const target = dates.map((_, i) => addDays(dates[0], i))
  if (!checkWeeklyDates(entry.id, target)) return
  saveWeeklyEdit(entry)
  includeDates(target)
  // Read every source before replacing any date, even when the two ranges overlap.
  entry.dayOverrides = Object.fromEntries(dates.map((from, i) => [target[i], remapDay(entry, from)]))
  setWeeklyDates(entry, target)
  weeklyAnchor.value = target[dates.indexOf(weeklyAnchor.value)] ?? target[0]
  expandedDay.value = target[dates.indexOf(expandedDay.value)] ?? ''
  invalidateDraft()
  showToast(`已顺延为连续 ${target.length} 天`, 'success')
}

function undoWeeklyEdit(entry: DateScheduleEntry) {
  const history = weeklyHistory.value[entry.id]
  const previous = history?.at(-1)
  const index = entries.value.findIndex((item) => item.id === entry.id)
  if (!previous || index < 0) return
  const dates = datesOfEntry(previous.entry)
  if (previous.movedEntry) dates.push(...datesOfEntry(previous.movedEntry))
  if (!checkWeeklyDates(entry.id, dates)) return
  includeDates(dates)
  entries.value[index] = previous.entry
  if (previous.movedEntry) entries.value.push(previous.movedEntry)
  history.pop()
  syncWeeklyPopover(datesOfEntry(previous.entry))
  invalidateDraft()
  showToast('已撤回上一步修改', 'success')
}

// Every row can swap with the same active days or move into the same free slots.
const weeklyDateOptions = computed(() => {
  const entry = openEntry.value
  if (!entry) return []
  const active = new Set(activeDatesOfEntry(entry))
  const candidates = new Set([...selectedDates.value, ...(entry.removedDates ?? []), ...active])
  return [...candidates]
    .filter((date) => active.has(date) || (!scheduledDateSet.value.has(date) && isDateInWindow(date)))
    .sort()
    .map((date) => ({
      value: date,
      label: `${date.slice(5)} ${WEEKDAY_LABELS[weekdayOf(date)]}${active.has(date) ? '' : ' · 空槽'}`,
    }))
})

function changeWeeklyDayDate(entry: DateScheduleEntry, oldDate: string, newDate: string) {
  if (oldDate === newDate) return
  const dates = activeDatesOfEntry(entry)
  if (!dates.includes(oldDate) || !weeklyDateOptions.value.some((option) => option.value === newDate)) return
  saveWeeklyEdit(entry)
  const overrides = (entry.dayOverrides ??= {})
  const original = remapDay(entry, oldDate)
  if (dates.includes(newDate)) {
    const other = remapDay(entry, newDate)
    overrides[newDate] = original
    overrides[oldDate] = other
    showToast(`已交换 ${oldDate.slice(5)} 和 ${newDate.slice(5)} 的任务`, 'success')
  } else {
    includeDates([newDate])
    overrides[newDate] = original
    delete overrides[oldDate]
    setWeeklyDates(entry, dates.map((date) => date === oldDate ? newDate : date).sort())
    if (weeklyAnchor.value === oldDate) weeklyAnchor.value = newDate
    showToast(`已将 ${oldDate.slice(5)} 的任务移至 ${newDate.slice(5)}`, 'success')
  }
  expandedDay.value = ''
  invalidateDraft()
}

// A move or trim can split a segment, merge it with a neighbour, or change its first date.
const anchorDate = computed(() => {
  const entry = openEntry.value
  if (!entry) return
  if (entry.kind !== 'weekly') return entry.date
  const active = activeDatesOfEntry(entry)
  const anchor = active.includes(weeklyAnchor.value) ? weeklyAnchor.value : active[0]
  const row = boardRows.value.find((row) => row.dates.includes(anchor))
  if (!row) return
  const col = row.dates.indexOf(anchor) + 1
  const segment = row.segments.find((seg) =>
    seg.entry.id === entry.id && col >= seg.startCol && col < seg.startCol + seg.spanCols,
  )
  return segment && row.dates[segment.startCol - 1]
})

function positionPopover() {
  const panel = popoverEl.value
  if (!panel || !anchorDate.value) return
  const segment = boardEl.value?.querySelector<HTMLElement>(`[data-board-anchor="${anchorDate.value}"]`)
  if (!segment) return
  const rect = segment.getBoundingClientRect()
  const width = Math.min(460, Math.max(360, rect.width), window.innerWidth - 24)
  const center = rect.left + rect.width / 2
  const left = Math.max(12, Math.min(center - width / 2, window.innerWidth - width - 12))
  const safeTop = Math.max(12, (document.querySelector('.ez-tasks-handle')?.getBoundingClientRect().bottom ?? 0) + 6)
  const bottom = window.innerHeight - 12
  const above = rect.top - 6 - safeTop
  const below = bottom - rect.bottom - 6
  const opensUp = above > below
  // Prefer leaving the trigger exposed. On short screens allow overlap to keep the list usable.
  const available = Math.max(0, bottom - safeTop)
  const maxHeight = Math.min(available, Math.max(above, below, 290))
  panel.style.visibility = available >= 28 ? 'visible' : 'hidden'
  panel.style.width = `${width}px`
  panel.style.maxHeight = `${maxHeight}px`
  const height = panel.offsetHeight
  const preferredTop = opensUp ? rect.top - height - 6 : rect.bottom + 6
  panel.style.left = `${left}px`
  panel.style.top = `${Math.max(safeTop, Math.min(preferredTop, bottom - height))}px`
  panel.style.transformOrigin = `${Math.max(0, Math.min(width, center - left))}px ${opensUp ? 'bottom' : 'top'}`
  updateTrimBounds()
}

function onPopoverPointerDown(event: PointerEvent) {
  if (props.activeDragKind || trimDrag.value || pendingTrim) return
  const target = event.target
  if (!(target instanceof Element) || popoverEl.value?.contains(target)) return
  // Card pickup only starts after a few pixels of movement. Leave its destination open.
  if (target.closest('[data-date-entry-id], [data-weekly-drag-source]')) return
  showPopover()
}

function onPopoverKeyDown(event: KeyboardEvent) {
  if (event.key !== 'Escape' || props.activeDragKind) return
  if (trimDrag.value || pendingTrim) cancelTrimDrag()
  else showPopover()
}

watch(popoverEl, (panel, _, onCleanup) => {
  if (!panel) return
  positionPopover()
  const observer = new ResizeObserver(positionPopover)
  observer.observe(panel)
  if (boardEl.value) observer.observe(boardEl.value)
  // Bubble so the teleported IosSelect and IosTimePicker menus can stop pointerdown.
  window.addEventListener('pointerdown', onPopoverPointerDown)
  window.addEventListener('keydown', onPopoverKeyDown)
  window.addEventListener('scroll', positionPopover, true)
  window.addEventListener('resize', positionPopover)
  onCleanup(() => {
    observer.disconnect()
    window.removeEventListener('pointerdown', onPopoverPointerDown)
    window.removeEventListener('keydown', onPopoverKeyDown)
    window.removeEventListener('scroll', positionPopover, true)
    window.removeEventListener('resize', positionPopover)
  })
}, { flush: 'post' })

watch([anchorDate, boardRows], positionPopover, { flush: 'post' })

// Reveal the expanded row without scrolling the page or moving the board anchor.
watch(expandedDay, (date) => {
  if (!date) return
  const list = popoverEl.value?.querySelector<HTMLElement>('[data-popover-list]')
  const row = list?.querySelector<HTMLElement>(`[data-weekly-day-drop="${date}"]`)
  if (!list || !row) return
  const bounds = list.getBoundingClientRect()
  const rect = row.getBoundingClientRect()
  if (rect.top < bounds.top || rect.bottom > bounds.bottom) {
    list.scrollTop += Math.min(rect.top - bounds.top, Math.max(0, rect.bottom - bounds.bottom))
  }
}, { flush: 'post' })

function showPopover(id = '', anchor = '') {
  if (openEntryId.value !== id) expandedDay.value = ''
  openEntryId.value = id
  weeklyAnchor.value = anchor
}

function inspectSegment(entry: DateScheduleEntry, anchor: string) {
  if (openEntryId.value === entry.id && anchorDate.value === anchor) showPopover()
  else showPopover(entry.id, anchor)
}

function toggleDay(date: string) {
  expandedDay.value = expandedDay.value === date ? '' : date
}

interface TrimDragState {
  pointerId: number
  entryId: string
  dateStr: string
  label: string
  x: number
  y: number
  outside: boolean
}

const trimDrag = ref<TrimDragState | null>(null)
let pendingTrim: {
  pointerId: number
  startX: number
  startY: number
  entryId: string
  dateStr: string
  label: string
} | null = null

let draggedDay = false

watch(
  () => props.draggingCardKey,
  (key) => {
    if (key.startsWith('date-weekly-day:')) {
      draggedDay = true
    } else if (draggedDay) {
      setTimeout(() => { draggedDay = false }, 0)
    }
  },
)

function onDayClick(e: MouseEvent, date: string) {
  if (draggedDay || props.activeDragKind || !isWeekly.value) return
  if (e.target instanceof Element && e.target.closest('button, input, select, .ez-no-drag')) return
  toggleDay(date)
}

function onWeeklyDayPointerDown(e: PointerEvent, entry: DateScheduleEntry, dateStr: string, label: string) {
  if (e.button !== 0 || props.activeDragKind || trimDrag.value || pendingTrim) return
  if (e.target instanceof Element && e.target.closest('button, input, select, .ez-no-drag')) return
  draggedDay = false
  const payload = extractWeeklyDayDragPayload(entry, dateStr)
  if (payload) {
    emit('press-weekly-day', e, payload, () => removeDayFromWeekly(entry.id, dateStr))
    return
  }
  startWeeklyDayDrag(e, entry.id, dateStr, label)
}

function startWeeklyDayDrag(e: PointerEvent, entryId: string, dateStr: string, label: string) {
  if (e.button !== 0 || props.activeDragKind || trimDrag.value || pendingTrim) return
  if (e.target instanceof Element && e.target.closest('button, input, select, .ez-no-drag')) return
  draggedDay = false
  pendingTrim = { pointerId: e.pointerId, startX: e.clientX, startY: e.clientY, entryId, dateStr, label }
  window.addEventListener('pointermove', onTrimPointerMove, { passive: false })
  window.addEventListener('pointerup', onTrimPointerUp)
  window.addEventListener('pointercancel', onTrimPointerCancel)
  window.addEventListener('blur', cancelTrimDrag)
}

function updateTrimBounds() {
  const drag = trimDrag.value
  if (drag) drag.outside = props.edgeAt(drag.x, drag.y) === 'edge-left'
}

function onTrimPointerMove(e: PointerEvent) {
  if (pendingTrim && e.pointerId === pendingTrim.pointerId) {
    if (Math.hypot(e.clientX - pendingTrim.startX, e.clientY - pendingTrim.startY) < 5) return
    draggedDay = true
    trimDrag.value = {
      pointerId: pendingTrim.pointerId,
      entryId: pendingTrim.entryId,
      dateStr: pendingTrim.dateStr,
      label: pendingTrim.label,
      x: e.clientX,
      y: e.clientY,
      outside: false,
    }
    pendingTrim = null
    document.body.style.userSelect = 'none'
    document.body.style.cursor = 'grabbing'
  }
  if (!trimDrag.value || e.pointerId !== trimDrag.value.pointerId) return
  e.preventDefault()
  trimDrag.value.x = e.clientX
  trimDrag.value.y = e.clientY
  updateTrimBounds()
}

const hasRestDays = computed(() => isWeekly.value && popoverItems.value.some((item) => item.slots.length === 0))

function removeAllRestDays(entryId: string) {
  const entry = entries.value.find((x) => x.id === entryId)
  if (!entry || entry.kind !== 'weekly') return
  const dates = activeDatesOfEntry(entry)
  const remaining = dates.filter((date) => dayDetails(entry, date).slots.length > 0)
  const removedCount = dates.length - remaining.length
  if (removedCount === 0) return
  saveWeeklyEdit(entry)
  if (remaining.length === 0) {
    deleteEntry(entryId)
    showToast('已移除全部休整日', 'info')
    return
  }
  setWeeklyDates(entry, remaining)
  syncWeeklyPopover(remaining)
  showToast(`已移除 ${removedCount} 个休整日，保留 ${remaining.length} 天`, 'success')
  invalidateDraft()
}

function removeDayFromWeekly(entryId: string, dateStr: string, opts?: { skipHistory?: boolean }) {
  const entry = entries.value.find((x) => x.id === entryId)
  if (!entry || entry.kind !== 'weekly') return
  const dates = activeDatesOfEntry(entry)
  if (!dates.includes(dateStr)) return
  if (!opts?.skipHistory) saveWeeklyEdit(entry)
  const remaining = dates.filter((date) => date !== dateStr)
  if (remaining.length === 0) {
    deleteEntry(entryId)
    showToast('已移除该周任务全部日期', 'info')
    return
  }
  setWeeklyDates(entry, remaining)
  syncWeeklyPopover(remaining)
  showToast(`已裁剪 ${dateStr.slice(5)}，当前周任务保留 ${remaining.length} 天（仅本次排班生效）`, 'success')
  invalidateDraft()
}

function onTrimPointerUp(e: PointerEvent) {
  if (pendingTrim && e.pointerId === pendingTrim.pointerId) {
    cancelTrimDrag()
    return
  }
  if (!trimDrag.value || e.pointerId !== trimDrag.value.pointerId) return
  const td = trimDrag.value
  td.x = e.clientX
  td.y = e.clientY
  updateTrimBounds()
  const outside = td.outside
  cancelTrimDrag()
  if (outside) {
    removeDayFromWeekly(td.entryId, td.dateStr)
  }
}

function onTrimPointerCancel(e: PointerEvent) {
  if ((pendingTrim && e.pointerId === pendingTrim.pointerId) || (trimDrag.value && e.pointerId === trimDrag.value.pointerId)) {
    cancelTrimDrag()
  }
}

function cancelTrimDrag() {
  pendingTrim = null
  trimDrag.value = null
  document.body.style.userSelect = ''
  document.body.style.cursor = ''
  window.removeEventListener('pointermove', onTrimPointerMove)
  window.removeEventListener('pointerup', onTrimPointerUp)
  window.removeEventListener('pointercancel', onTrimPointerCancel)
  window.removeEventListener('blur', cancelTrimDrag)
}

function deleteEntry(entryId: string) {
  entries.value = entries.value.filter((x) => x.id !== entryId)
  delete weeklyHistory.value[entryId]
  showPopover()
  invalidateDraft()
}

// ==================== Apply -> Generate One-Time Temporary Block (No Page Refresh!) ====================
async function handleApplyDateSchedule() {
  if (applyingDateSchedule.value) return
  reconcileEntriesWithSelection()
  if (entries.value.length === 0) {
    showToast('请先将上方「可用任务」拖入右侧日期节点中', 'error')
    return
  }
  const allDates = new Set<string>()
  const normalizedEntries: DateScheduleEntry[] = []
  for (const e of entries.value) {
    const dates = activeDatesOfEntry(e)
    if (dates.length === 0) continue
    dates.forEach((d) => allDates.add(d))
    normalizedEntries.push(normalizedEntry(e))
  }
  if (allDates.size === 0 || normalizedEntries.length === 0) {
    showToast('当前排班没有有效的日期安排', 'error')
    return
  }
  const sortedDates = Array.from(allDates).sort()
  const startDate = sortedDates[0]
  const endDate = sortedDates[sortedDates.length - 1]
  const cleanName = scheduleName.value.trim() || '日期排班'
  const submitVersion = draftVersion.value

  applyingDateSchedule.value = true
  dateConflictHint.value = ''
  try {
    // Does NOT refresh the page — generates a one-time draggable temporary block to the left of Apply!
    const created = await api.createDateSchedule({
      name: cleanName,
      startDate,
      endDate,
      entries: await materializeSnapshots(normalizedEntries),
    })
    await refreshTasksAndPlans()
    if (draftVersion.value !== submitVersion) {
      // Draft changed while request was in flight; discard stale response.
      return
    }
    appState.dateSchedules[created.id] = created
    tempBlock.value = created
    showToast(`已生成临时日期排班「${created.name}」，请拖入左上角「生效任务序列」立即激活`, 'success')
  } catch (err) {
    clearFailedSnapshotWrites()
    if (draftVersion.value !== submitVersion) return
    dateConflictHint.value = err instanceof Error ? err.message : '生成日期排班失败'
    showToast(dateConflictHint.value, 'error')
  } finally {
    applyingDateSchedule.value = false
  }
}

function consumeTempBlock(instanceId: string) {
  if (tempBlock.value?.id === instanceId) {
    tempBlock.value = null
  }
}

const tempBlockChain = computed<CollapsedChainNode[]>(() => {
  if (!tempBlock.value) return []
  const inst = tempBlock.value
  return inst.entries.slice(0, 6).map((e) => {
    const start = e.date || inst.startDate || ''
    const end = e.endDate || ''
    const rangeLabel =
      e.kind === 'weekly' && start && end && end !== start
        ? `${start.slice(5)}~${end.slice(5)}`
        : start
          ? start.slice(5)
          : e.localTime || inst.startDate.slice(5)
    return {
      times: [rangeLabel],
      label: entryDisplayName(e),
    }
  })
})

onDeactivated(() => {
  showPopover()
  if (clockRefreshTimer) {
    clearInterval(clockRefreshTimer)
    clockRefreshTimer = null
  }
  document.removeEventListener('visibilitychange', onVisibilityChange)
  document.removeEventListener('pointerdown', onPRTSDropdownOutsideClick)
  stopCalendarSwipe()
  clearBoardHover()
  cancelTrimDrag()
})

defineExpose({
  trimDrag,
  updateTrimBounds,
  deleteEntry,
  handleBoardDrop,
  evaluateBoardDrop,
  clearBoardHover,
  consumeTempBlock,
  extractWeeklyPlanEntries,
})
</script>

<template>
  <div class="flex w-full flex-col gap-3 bg-[var(--bg-canvas)] px-4 pb-4">
    <!-- Main 2-Column Date Schedule Workspace: Left 2x2 90-Day Calendar + PRTS | Right Date Nodes + Spanning Weekly Bars -->
    <div class="grid grid-cols-1 gap-4 xl:grid-cols-12">
      <!-- ==================== LEFT: 2x2 Four-Month 90-Day Calendar + PRTS Activity Bars ==================== -->
      <section class="ez-card flex flex-col gap-3 p-4 xl:col-span-6">
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] pb-2.5">
          <div class="flex items-center gap-2">
            <Calendar class="h-4 w-4 text-[var(--accent)]" />
            <h3 class="text-sm font-bold text-[var(--text-primary)]">90 天日历 · PRTS 活动同步</h3>
            <span
              class="rounded-full px-2 py-0.5 text-[10px] font-semibold"
              :class="
                appState.prtsFeed?.source === 'live'
                  ? 'bg-[var(--success-soft)] text-[var(--success)]'
                  : 'bg-[var(--warning-soft)] text-[var(--warning)]'
              "
            >
              {{
                appState.prtsFeed?.source === 'live'
                  ? 'PRTS 实时'
                  : appState.prtsFeed?.source === 'cache'
                    ? 'PRTS 缓存'
                    : '参考活动'
              }}
            </span>
          </div>

          <div class="flex flex-wrap items-center gap-1.5">
            <!-- Collapsible PRTS Activity Info Dropdown -->
            <div ref="prtsDropdownRef" class="relative">
              <button
                type="button"
                class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md border px-2 py-1 text-[10.5px] font-medium transition"
                :class="
                  prtsDropdownOpen
                    ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
                    : 'border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] hover:border-[var(--accent)] hover:text-[var(--accent)]'
                "
                @click="prtsDropdownOpen = !prtsDropdownOpen"
              >
                <span>活动信息</span>
                <span
                  v-if="prtsEvents.length > 0"
                  class="rounded bg-[var(--bg-surface-hover)] px-1 font-mono text-[9.5px] tabular-nums text-[var(--text-muted)]"
                >
                  {{ visiblePrtsEvents.length }}/{{ prtsEvents.length }}
                </span>
                <ChevronDown
                  class="h-3 w-3 transition-transform duration-150"
                  :class="{ 'rotate-180': prtsDropdownOpen }"
                />
              </button>

              <Transition name="ios-pop">
                <div
                  v-if="prtsDropdownOpen"
                  class="ez-card absolute right-0 top-full z-40 mt-1.5 w-80 max-w-[calc(100vw-2rem)] overflow-hidden p-2"
                  style="box-shadow: var(--shadow-popover)"
                >
                  <div class="flex items-center justify-between border-b border-[var(--border-subtle)] px-2 pb-1.5 text-[10.5px]">
                    <span class="font-semibold text-[var(--text-primary)]">活动信息（点击切换日历显示）</span>
                    <span class="text-[var(--text-muted)]">默认 SideStory / 故事集</span>
                  </div>
                  <div v-if="prtsEvents.length > 0" class="mt-1.5 max-h-64 space-y-1 overflow-y-auto pr-0.5">
                    <button
                      v-for="ev in prtsEvents"
                      :key="ev.id"
                      type="button"
                      class="ez-press flex w-full cursor-pointer items-center justify-between gap-2 rounded-lg border px-2 py-1.5 text-left text-[11px] transition"
                      :class="
                        isPRTSEventVisible(ev)
                          ? 'border-[var(--accent)]/40 bg-[var(--accent-soft)]/50 text-[var(--text-primary)]'
                          : 'border-transparent bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)] hover:bg-[var(--bg-surface-hover)]'
                      "
                      @click="togglePRTSEventVisibility(ev)"
                    >
                      <div class="flex min-w-0 items-center gap-2">
                        <span
                          class="h-2.5 w-2.5 shrink-0 rounded-full border"
                          :style="prtsBarStyle(ev)"
                        />
                        <div class="min-w-0">
                          <div class="truncate font-semibold">{{ ev.title }}</div>
                          <div class="font-mono text-[9.5px] text-[var(--text-muted)]">
                            {{ ev.startDate.slice(5) }} ~ {{ ev.endDate.slice(5) }}
                          </div>
                        </div>
                      </div>
                      <EzCheckbox :model-value="isPRTSEventVisible(ev)" size="sm" decorative />
                    </button>
                  </div>
                  <div v-else class="px-2 py-4 text-center text-[11px] text-[var(--text-muted)]">
                    暂无同步到的 PRTS 活动，可点击「刷新」重试
                  </div>
                </div>
              </Transition>
            </div>

            <button
              type="button"
              class="ez-press cursor-pointer rounded-md border border-[var(--border-subtle)] px-2 py-1 text-[10.5px] font-medium text-[var(--text-secondary)] hover:border-[var(--accent)] hover:text-[var(--accent)]"
              @click="appendNextDays(7)"
            >
              +7天
            </button>
            <button
              type="button"
              class="ez-press cursor-pointer rounded-md border border-[var(--border-subtle)] px-2 py-1 text-[10.5px] font-medium text-[var(--text-muted)] hover:text-[var(--danger)]"
              @click="clearSelection"
            >
              清空
            </button>
            <button
              type="button"
              :disabled="refreshingPRTS"
              class="ez-press inline-flex cursor-pointer items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2 py-1 text-[10.5px] font-medium text-[var(--text-secondary)] hover:text-[var(--accent)]"
              @click="handleRefreshPRTS"
            >
              <RefreshCw class="h-3 w-3" :class="{ 'animate-spin': refreshingPRTS }" />
              刷新
            </button>
          </div>
        </div>

        <!-- 2x2 Four-Month Grid (Date Nodes + Multi-Day PRTS Spanning Bars below each week row) -->
        <div class="grid grid-cols-1 gap-3 select-none md:grid-cols-2" :class="{ 'cursor-crosshair': swipingCalendar }">
          <div
            v-for="month in fourMonths"
            :key="month.key"
            class="ez-card-subtle flex flex-col gap-1.5 p-2.5"
          >
            <div class="flex items-center justify-between px-1">
              <span class="text-xs font-bold text-[var(--text-primary)]">{{ month.label }}</span>
              <span class="text-[9.5px] text-[var(--text-muted)]">点按或滑动切换日期</span>
            </div>

            <!-- Weekday Headers (Mon -> Sun) -->
            <div class="grid grid-cols-7 gap-1 text-center text-[10px] font-medium text-[var(--text-muted)]">
              <span v-for="d in ['一', '二', '三', '四', '五', '六', '日']" :key="d">{{ d }}</span>
            </div>

            <!-- Week Rows -->
            <div class="space-y-1">
              <div v-for="wk in month.weeks" :key="wk.key" class="space-y-0.5">
                <!-- Day Bubbles Row (Image 3 style) -->
                <div class="grid grid-cols-7 place-items-center gap-1">
                  <template v-for="(cell, ci) in wk.days" :key="ci">
                    <div v-if="!cell" class="h-7 w-7" />
                    <button
                      v-else
                      type="button"
                      :data-cal-date="cell.enabled ? cell.dateStr : undefined"
                      :disabled="!cell.enabled"
                      class="relative flex h-7 w-7 touch-none items-center justify-center rounded-[5px] border text-[11px] font-semibold transition-all duration-150"
                      :class="[
                        !cell.enabled
                          ? 'cursor-not-allowed border-transparent text-[var(--text-muted)]/35'
                          : selectedSet.has(cell.dateStr)
                            ? 'cursor-pointer border-[var(--accent)] bg-[var(--accent)] text-[var(--accent-fg)] shadow-xs scale-[1.04]'
                            : cell.isToday
                              ? 'cursor-pointer border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
                              : 'cursor-pointer border-[var(--border-strong)]/70 bg-[var(--bg-surface)] text-[var(--text-primary)] hover:border-[var(--accent)] hover:bg-[var(--accent-soft)]',
                      ]"
                      @pointerdown="onCalendarPointerDown($event, cell)"
                    >
                      {{ cell.dayNum }}
                      <!-- Tiny dot when this date already has a scheduled task -->
                      <span
                        v-if="scheduledDateSet.has(cell.dateStr)"
                        class="absolute -bottom-0.5 h-1.5 w-1.5 rounded-full"
                        :class="selectedSet.has(cell.dateStr) ? 'bg-white' : 'bg-[var(--block-weekly)]'"
                      />
                    </button>
                  </template>
                </div>

                <!-- PRTS Multi-Day Spanning Activity Bars under this week row (Image 2 layout adapted to panel tokens) -->
                <div
                  v-if="wk.bars.length > 0"
                  class="grid grid-cols-7 gap-x-0.5 gap-y-0.5 px-0.5 pt-0.5"
                >
                  <button
                    v-for="bar in wk.bars"
                    :key="`${wk.key}-${bar.event.id}`"
                    type="button"
                    class="flex h-[15px] cursor-pointer items-center truncate border px-1 text-[9px] leading-none font-semibold transition hover:brightness-110"
                    :class="[
                      bar.continuesLeft ? 'rounded-l-none border-l-0' : 'rounded-l-full',
                      bar.continuesRight ? 'rounded-r-none border-r-0' : 'rounded-r-full',
                    ]"
                    :style="{
                      ...prtsBarStyle(bar.event),
                      gridColumn: `${bar.startCol} / span ${bar.spanCols}`,
                      gridRow: bar.lane + 1,
                    }"
                    :title="`${bar.event.title}（${bar.event.startDate} ~ ${bar.event.endDate}）· 点击选中活动日期`"
                    @click.stop="selectEventRange(bar.event)"
                  >
                    <span v-if="bar.continuesLeft" class="mr-0.5 opacity-75">‹</span>
                    <span class="truncate">{{ bar.event.title }}</span>
                    <span v-if="bar.continuesRight" class="ml-auto pl-0.5 opacity-75">›</span>
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>

        <!-- Bottom Legend (matching Image 2 footer info cleanly) -->
        <div class="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] pt-2 text-[10.5px] text-[var(--text-muted)]">
          <div class="flex items-center gap-3">
            <span class="inline-flex items-center gap-1">
              <span class="inline-block h-2 w-4 rounded-full border border-[var(--prts-blue)] bg-[var(--prts-blue-soft)]" />
              实色 进行中
            </span>
            <span class="inline-flex items-center gap-1">
              <span class="inline-block h-2 w-4 rounded-full border border-dashed border-[var(--prts-amber)] bg-[var(--prts-amber-soft)]/50" />
              虚线 计划中
            </span>
            <span class="inline-flex items-center gap-1">
              <span class="inline-block h-2 w-2 rounded-full bg-[var(--accent)]" />
              已选 {{ selectedDates.length }} 天
            </span>
          </div>
          <span>已显示 {{ visiblePrtsEvents.length }} / {{ prtsEvents.length }} 项 PRTS 活动</span>
        </div>
      </section>

      <!-- ==================== RIGHT: Date Nodes + Spanning Weekly Task Bars + Bottom-Right Apply ==================== -->
      <section class="ez-card flex flex-col justify-between gap-4 p-4 xl:col-span-6">
        <div class="space-y-3">
          <div class="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] pb-2.5">
            <div>
              <h3 class="text-sm font-bold text-[var(--text-primary)]">日期排班</h3>
              <p class="mt-0.5 text-[11px] text-[var(--text-muted)]">
                拖放任务到日期节点，或拖动画板上的任务调整排班。点击任务块可展开编辑。
              </p>
            </div>
            <span class="rounded-md bg-[var(--bg-surface-hover)] px-2 py-0.5 font-mono text-[11px] font-semibold text-[var(--text-secondary)]">
              已选 {{ selectedDates.length }} 天 · 已排 {{ scheduledDateSet.size }} 天
            </span>
          </div>

          <!-- Empty Selection State -->
          <div
            v-if="boardRows.length === 0"
            class="flex min-h-[260px] flex-col items-center justify-center rounded-xl border border-dashed border-[var(--border-strong)] bg-[var(--bg-surface-subtle)]/60 p-6 text-center text-xs text-[var(--text-muted)]"
          >
            请在左侧 90 天日历点击或滑动选择日期
          </div>

          <!-- Rows of Date Nodes + Spanning Task Bars directly below (Image 1!) -->
          <div v-else ref="boardEl" class="max-h-[470px] space-y-4 overflow-x-hidden overflow-y-auto px-1 pb-1">
            <div v-for="(row, rowIdx) in boardRows" :key="row.key" class="space-y-2">
              <!-- Date Nodes Row -->
              <div
                class="grid gap-2"
                :style="{ gridTemplateColumns: `repeat(${COLS_PER_ROW}, minmax(0, 1fr))` }"
              >
                <div
                  v-for="(ds, ci) in row.dates"
                  :key="ds"
                  :data-date-slot="ds"
                  class="group/node relative flex flex-col items-center gap-1"
                >
                  <!-- Month indicator when first cell or month changes -->
                  <span
                    class="h-3.5 text-[9.5px] font-semibold text-[var(--accent)]"
                  >
                    {{
                      (rowIdx === 0 && ci === 0) ||
                      ds.slice(8) === '01' ||
                      (ci > 0 && row.dates[ci - 1].slice(0, 7) !== ds.slice(0, 7))
                        ? `${Number(ds.slice(5, 7))}月`
                        : ''
                    }}
                  </span>

                  <!-- Large Date Node (matching Image 1) -->
                  <div
                    class="relative flex aspect-square w-full max-w-12 flex-col items-center justify-center rounded-[7px] border-2 transition-all duration-200"
                    :class="[
                      hover?.date === ds
                        ? 'scale-110 border-[var(--accent)] bg-[var(--accent-soft)] shadow-md ring-4 ring-[var(--accent)]/20'
                        : scheduledDateSet.has(ds)
                          ? 'border-[var(--accent)]/80 bg-[var(--bg-surface)] text-[var(--text-primary)] shadow-xs'
                          : 'border-[var(--border-strong)] bg-[var(--bg-surface-subtle)] text-[var(--text-secondary)]',
                    ]"
                  >
                    <span class="text-sm leading-none font-bold">{{ Number(ds.slice(8)) }}</span>
                    <span class="mt-0.5 text-[9px] leading-none text-[var(--text-muted)]">
                      {{ WEEKDAY_LABELS[weekdayOf(ds)].slice(1) }}
                    </span>

                    <!-- Quick unselect date button -->
                    <button
                      type="button"
                      title="移出该日期"
                      class="ez-no-drag absolute -top-1 -right-1 flex h-4 w-4 cursor-pointer items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[10px] text-[var(--text-muted)] opacity-0 shadow-xs transition group-hover/node:opacity-100 hover:border-[var(--danger)] hover:text-[var(--danger)]"
                      @click.stop="setDateSelected(ds, false)"
                    >
                      ×
                    </button>
                  </div>
                </div>
              </div>

              <!-- Task Bars Track directly beneath Date Nodes -->
              <div
                class="grid gap-2"
                :style="{ gridTemplateColumns: `repeat(${COLS_PER_ROW}, minmax(0, 1fr))` }"
              >
                <!-- Scheduled Segments (Weekly Spanning Bar OR Daily/Single Box) -->
                <div
                  v-for="seg in row.segments"
                  :key="seg.key"
                  :data-date-entry-id="seg.entry.id"
                  :data-landing-id="seg.entry.id"
                  :data-segment-start="seg.entry.kind === 'weekly' ? row.dates[seg.startCol - 1] : undefined"
                  :data-board-anchor="row.dates[seg.startCol - 1]"
                  :data-segment-span="seg.spanCols"
                  :aria-expanded="anchorDate === row.dates[seg.startCol - 1]"
                  :data-date-slot="seg.entry.kind !== 'weekly' ? seg.entry.date : undefined"
                  class="group/seg relative flex min-h-[54px] min-w-0 cursor-grab touch-none select-none flex-col items-center justify-center border px-2 py-1.5 text-center transition-all duration-200 hover:shadow-md"
                  :class="[
                    seg.continuesLeft ? 'rounded-l-sm border-l-dashed' : 'rounded-l-xl',
                    seg.continuesRight ? 'rounded-r-sm border-r-dashed' : 'rounded-r-xl',
                    draggingCardKey === `date-board:${seg.entry.id}` ? 'scale-95 opacity-35' : '',
                    hover?.entryId === seg.entry.id && !hover.error ? 'ring-2 ring-[var(--accent)]' : '',
                    hover?.entryId === seg.entry.id && hover.error ? 'ez-drop-forbidden' : '',
                  ]"
                  :style="{
                    ...cardStyle(seg.entry.kind, seg.entry.dailyPlanId, seg.entry.override),
                    gridColumn: `${seg.startCol} / span ${seg.spanCols}`,
                    gridRow: 1,
                  }"
                  @pointerdown="emit('press-entry', $event, seg.entry, entryDisplayName(seg.entry))"
                  @click="draggingCardKey !== `date-board:${seg.entry.id}` && inspectSegment(seg.entry, row.dates[seg.startCol - 1])"
                >
                  <button
                    type="button"
                    title="移除该排班块"
                    class="ez-no-drag absolute top-1 right-1 z-10 flex h-5 w-5 cursor-pointer items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[10px] text-[var(--text-muted)] opacity-0 shadow-xs transition group-hover/seg:opacity-100 focus-visible:opacity-100 hover:border-[var(--danger)] hover:text-[var(--danger)]"
                    @pointerdown.stop
                    @click.stop="deleteEntry(seg.entry.id)"
                  >
                    ×
                  </button>

                  <div class="flex max-w-full items-center gap-1">
                    <span v-if="seg.continuesLeft" class="text-[10px] text-[var(--text-muted)]">‹</span>
                    <span class="truncate text-xs font-bold text-[var(--text-primary)]">
                      {{ entryDisplayName(seg.entry) }}
                    </span>
                    <span v-if="seg.continuesRight" class="text-[10px] text-[var(--text-muted)]">›</span>
                  </div>

                  <div class="mt-0.5 flex max-w-full items-center gap-1 overflow-hidden whitespace-nowrap text-[9.5px] font-medium text-[var(--text-secondary)]">
                    <template v-if="seg.entry.kind === 'weekly'">
                      <span class="shrink-0 rounded bg-[var(--bg-surface)]/75 px-1 text-[var(--block-weekly)]">跨 {{ seg.activeCount }} 天</span>
                      <span
                        v-if="(seg.entry.removedDates?.length ?? 0) > 0"
                        class="truncate rounded bg-[var(--bg-surface)]/80 px-1 text-[var(--block-weekly)]"
                      >
                        已裁剪
                      </span>
                    </template>
                    <template v-else-if="seg.entry.kind === 'daily'">
                      <span>日任务</span>
                      <span
                        v-if="(seg.entry.override?.insertedTasks?.length ?? 0) > 0"
                        class="rounded bg-[var(--block-single-soft)] px-1 text-[var(--block-single)]"
                      >
                        +{{ seg.entry.override?.insertedTasks?.length }}
                      </span>
                    </template>
                    <span
                      v-else-if="seg.entry.override?.compositeTasks?.length"
                      class="truncate rounded bg-[var(--bg-surface)]/80 px-1 text-[var(--block-single)]"
                    >
                      日格式 ({{ 1 + seg.entry.override.compositeTasks.length }})
                    </span>
                    <span v-else class="font-mono">{{ seg.entry.localTime || '08:00' }}</span>
                  </div>
                  <div
                    v-if="seg.activeCount >= 2 && seg.uniqueNames?.length"
                    class="mt-0.5 w-full truncate text-[10.5px] font-medium text-[var(--text-secondary)]"
                    :title="seg.uniqueNames.join(' · ')"
                  >
                    {{ seg.uniqueNames.join(' · ') }}
                  </div>
                </div>

                <!-- Empty Date Drop Slots -->
                <div
                  v-for="empty in row.emptyCols"
                  :key="`empty-${empty.dateStr}`"
                  :data-date-slot="empty.dateStr"
                  class="flex min-h-[54px] items-center justify-center rounded-xl border border-dashed text-[10px] transition-all duration-150"
                  :class="
                    hover?.date === empty.dateStr
                      ? 'ez-snap-placeholder font-semibold text-[var(--accent)]'
                      : activeDragKind && ['library', 'editor', 'sequence', 'date-board', 'daily-composer', 'weekly-composer', 'weekly-slot', 'date-slot-sub', 'date-weekly-day'].includes(activeDragSource)
                        ? 'border-[var(--accent)]/60 bg-[var(--accent-soft)]/35 text-[var(--accent)]'
                        : 'border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/45 text-[var(--text-muted)]/60'
                  "
                  :style="{ gridColumn: `${empty.col} / span 1`, gridRow: 1 }"
                >
                  {{ hover?.date === empty.dateStr ? '松手排入' : '空槽' }}
                </div>
              </div>
            </div>
          </div>

          <p
            v-if="dateConflictHint"
            class="rounded-lg bg-[var(--danger-soft)] px-3 py-2 text-xs font-medium text-[var(--danger)]"
          >
            {{ dateConflictHint }}
          </p>
        </div>

        <!-- ==================== BOTTOM-RIGHT: Temporary One-Time Block (Left) + Rename & Apply (Right) ==================== -->
        <div class="flex flex-col gap-3 border-t border-[var(--border-subtle)] pt-3 sm:flex-row sm:items-end sm:justify-between">
          <!-- Left of Apply: Generated Temporary One-Time Date Schedule Block + Prominent Callout -->
          <div class="flex min-h-[82px] flex-1 flex-col justify-end gap-2">
            <Transition name="ios-pop">
              <div
                v-if="tempBlock"
                class="flex flex-wrap items-center gap-3 rounded-xl border-2 border-[var(--block-date)] bg-[var(--block-date-soft)]/65 p-2.5 shadow-sm"
              >
                <TaskBlockCard
                  :id="tempBlock.id"
                  kind="date_schedule"
                  :name="tempBlock.name"
                  :time-label="`${tempBlock.startDate.slice(5)}~${tempBlock.endDate.slice(5)}`"
                  :chain="tempBlockChain"
                  :dragging="draggingCardKey === `date-temp:${tempBlock.id}`"
                  @pick-up="emit('pick-up-temp', { ev: $event, instance: tempBlock })"
                />

                <div class="min-w-[160px] flex-1 space-y-1">
                  <div class="inline-flex items-center gap-1 rounded-full bg-[var(--block-date)] px-2 py-0.5 text-[10.5px] font-bold text-white shadow-xs">
                    <AlertCircle class="h-3 w-3" />
                    仅能一次性拖入左上角生效任务序列，不存入右上角
                  </div>
                  <p class="text-[11px] leading-snug text-[var(--text-secondary)]">
                    按住左侧橙色临时排班块向上拖入顶部「生效任务序列」即可立即激活并刷新（不会覆盖右上角模板库）。
                  </p>
                </div>
              </div>
            </Transition>

            <div
              v-if="!tempBlock"
              class="rounded-lg border border-dashed border-[var(--border-subtle)] px-3 py-2.5 text-[11px] text-[var(--text-muted)]"
            >
              点击右侧「应用」将在此生成一次性临时排班块（不会刷新页面，也不存入右上角可用任务）
            </div>
          </div>

          <!-- Right: Rename Input above Apply Button (Default: 日期排班) -->
          <div class="flex w-full shrink-0 flex-col gap-2 sm:w-44">
            <div class="space-y-1">
              <label class="text-[10.5px] font-semibold text-[var(--text-secondary)]">排班重命名</label>
              <input
                v-model="scheduleName"
                type="text"
                placeholder="日期排班"
                class="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)] px-2.5 py-1.5 text-xs font-medium text-[var(--text-primary)] outline-none focus:border-[var(--block-date)]"
              />
            </div>

            <button
              type="button"
              :disabled="applyingDateSchedule || entries.length === 0"
              class="ez-press inline-flex cursor-pointer items-center justify-center gap-1.5 rounded-lg bg-[var(--block-date)] px-4 py-2 text-xs font-bold text-white shadow-sm transition hover:opacity-95 disabled:cursor-not-allowed disabled:opacity-45"
              @click="handleApplyDateSchedule"
            >
              <Check class="h-3.5 w-3.5" />
              {{ applyingDateSchedule ? '生成中…' : '应用' }}
            </button>
          </div>
        </div>
      </section>
    </div>

    <Teleport to="body">
      <Transition name="ios-pop">
        <div
          v-if="openEntry"
          ref="popoverEl"
          data-drop-layer
          :data-expanded-weekly="isWeekly ? openEntry.id : undefined"
          class="schedule-popover ez-card fixed z-[95] flex flex-col gap-3 overflow-y-auto overscroll-contain p-3"
          style="box-shadow: var(--shadow-popover)"
        >
          <div class="flex shrink-0 items-center justify-between gap-2 border-b border-[var(--border-subtle)] pb-2.5">
            <div class="min-w-0">
              <h4 class="truncate text-sm font-bold text-[var(--text-primary)]">
                {{ isWeekly ? '' : openEntry.date?.slice(5) + ' · ' }}{{ entryDisplayName(openEntry) }}
              </h4>
              <p class="mt-0.5 text-[11px] text-[var(--text-muted)]">
                {{ isWeekly ? '展开可微调当天时段，拖入日任务可插入新一天。拖至左侧回收区可移除当天。' : '此处时间微调仅影响当日实例，不修改原模板' }}
              </p>
            </div>
            <div v-if="isWeekly" class="flex shrink-0 items-center gap-1.5 self-start">
              <button
                type="button"
                :disabled="!canCompact"
                title="从首日开始排为连续日期"
                class="ez-press cursor-pointer rounded-lg bg-[var(--accent-soft)] px-2.5 py-1 text-xs font-semibold text-[var(--accent)] disabled:cursor-default disabled:opacity-40"
                @click="compactWeeklyDates(openEntry)"
              >
                顺延
              </button>
              <button
                type="button"
                :disabled="!weeklyHistory[openEntry.id]?.length"
                class="ez-press cursor-pointer rounded-lg border border-[var(--border-subtle)] px-2.5 py-1 text-xs font-semibold text-[var(--text-secondary)] enabled:hover:bg-[var(--bg-surface-hover)] disabled:cursor-default disabled:opacity-40"
                @click="undoWeeklyEdit(openEntry)"
              >
                撤回
              </button>
            </div>
            <button
              v-else
              type="button"
              class="shrink-0 cursor-pointer rounded-md p-1 text-[var(--text-muted)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--text-primary)]"
              aria-label="收起排班详情"
              @click="showPopover()"
            >
              <X class="h-4 w-4" />
            </button>
          </div>

          <div
            :key="openEntry.id"
            data-popover-list
            :data-weekly-list="isWeekly ? '' : undefined"
            :data-date-entry-id="openEntry.id"
            class="min-h-16 max-h-[min(52vh,360px)] space-y-1.5 overflow-y-auto overscroll-contain p-0.5"
          >
            <div
              v-for="(item, index) in popoverItems"
              :key="item.date"
              :data-weekly-day-drop="isWeekly ? item.date : undefined"
              :data-date-entry-id="openEntry.id"
              :data-landing-id="isWeekly ? dayLandingId(openEntry, item.date) : undefined"
              :style="isWeekly ? item.style : undefined"
              :class="{
                'cursor-grab select-none rounded-xl border px-2.5 py-2': isWeekly,
                'opacity-30 scale-95': trimDrag?.dateStr === item.date || draggingCardKey === `date-weekly-day:${openEntry.id}:${item.date}`,
                'ring-2 ring-[var(--accent)]': hover?.day === item.date,
                'shadow-[0_-2px_0_var(--accent)]': hover?.entryId === openEntry.id && hover.insertAt === index,
              }"
              @pointerdown="isWeekly && onWeeklyDayPointerDown($event, openEntry, item.date, `${item.date.slice(5)} ${WEEKDAY_LABELS[weekdayOf(item.date)]}`)"
              @click="onDayClick($event, item.date)"
            >
              <div
                v-if="isWeekly"
                class="flex cursor-grab touch-none items-center gap-2 active:cursor-grabbing"
              >
                <IosSelect
                  :model-value="item.date"
                  :options="weeklyDateOptions"
                  compact
                  @update:model-value="changeWeeklyDayDate(openEntry, item.date, String($event))"
                />
                <span class="min-w-0 flex-1 truncate text-xs font-semibold text-[var(--text-primary)]" :title="item.names.join(' · ')">
                  {{ item.names.join(' · ') || '休整日' }}
                </span>
                <button
                  type="button"
                  class="ez-no-drag shrink-0 cursor-pointer rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-0.5 text-[10.5px] font-semibold text-[var(--text-secondary)] shadow-2xs hover:border-[var(--accent)] hover:text-[var(--accent)]"
                  :aria-expanded="expandedDay === item.date"
                  @click.stop="toggleDay(item.date)"
                >
                  {{ expandedDay === item.date ? '收起' : '展开' }}
                </button>
                <button
                  type="button"
                  title="裁剪移除这一天"
                  class="ez-no-drag ez-press shrink-0 cursor-pointer rounded-md p-1 text-[var(--text-muted)] hover:bg-[var(--danger-soft)] hover:text-[var(--danger)]"
                  @click.stop="removeDayFromWeekly(openEntry.id, item.date)"
                >
                  <Trash2 class="h-3.5 w-3.5" />
                </button>
              </div>

              <div
                v-if="!isWeekly || expandedDay === item.date"
                data-slot-list
                class="cursor-default space-y-1.5 pt-1.5"
                @pointerdown.stop
                @click.stop
                :class="{ 'mt-1.5 border-t border-[var(--border-subtle)]': isWeekly }"
              >
                <div
                  v-for="(slot, slotIndex) in item.slots"
                  :key="slot.id"
                  data-slot-row
                  class="relative flex cursor-grab touch-none items-center gap-1.5 rounded-lg border px-2 py-1 text-[11px] select-none transition-[opacity,transform] duration-150 active:cursor-grabbing"
                  @pointerdown.stop="pressDateSlot($event, openEntry, item.date, slot)"
                  :class="[
                    slot.tone === 'weekly'
                      ? 'border-[var(--block-weekly)]/45 bg-[var(--block-weekly-soft)] text-[var(--text-primary)]'
                      : slot.tone === 'daily'
                        ? 'border-[var(--block-daily)]/45 bg-[var(--block-daily-soft)] text-[var(--text-primary)]'
                        : 'border-[var(--block-single)]/45 bg-[var(--block-single-soft)] text-[var(--text-primary)]',
                    draggingCardKey === `date-slot-sub:${openEntry.id}:${item.date}:${slot.id}`
                      ? 'scale-[0.97] border-dashed opacity-30'
                      : '',
                    hover?.entryId === openEntry.id && (!isWeekly || hover.day === item.date) && hover.slotInsertAt === slotIndex
                      ? 'slot-insert'
                      : '',
                  ]"
                >
                  <Clock class="h-3 w-3 shrink-0 text-[var(--text-muted)]" />
                  <IosTimePicker
                    :model-value="slot.time"
                    :saved-once="true"
                    compact
                    @save="updateSlotTime(openEntry, item.date, slot, $event)"
                  />
                  <span class="min-w-0 flex-1 truncate font-semibold" :title="taskNameById(slot.taskId)">
                    {{ taskNameById(slot.taskId) }}
                  </span>
                  <span
                    v-if="slot.overridden"
                    class="h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--accent)]"
                    title="单实例时间微调"
                  />
                  <button
                    type="button"
                    title="移除此单次任务"
                    class="ez-no-drag cursor-pointer rounded px-1 text-sm text-[var(--text-muted)] hover:bg-[var(--danger-soft)] hover:text-[var(--danger)]"
                    @click.stop="removeSlot(openEntry, item.date, slot)"
                  >
                    ×
                  </button>
                </div>
                <div
                  class="relative py-1 text-center text-[10px] font-medium text-[var(--accent)]"
                  :class="{ 'slot-insert': hover?.entryId === openEntry.id && (!isWeekly || hover.day === item.date) && hover.slotInsertAt === item.slots.length }"
                >
                  松手即可将单次任务插入此日
                </div>
              </div>
            </div>
          </div>

          <div
            v-if="isWeekly"
            data-weekly-append
            :data-date-entry-id="openEntry.id"
            class="shrink-0 rounded-lg border border-dashed px-2 py-3 text-center text-xs font-medium"
            :class="hover?.entryId === openEntry.id && hover.insertAt === popoverItems.length
              ? 'ez-snap-placeholder border-[var(--accent)] text-[var(--accent)]'
              : 'border-[var(--border-strong)] text-[var(--text-muted)]'"
          >
            ＋ 拖入单次或日任务，追加为新一天
          </div>

          <div class="flex shrink-0 items-center justify-between border-t border-[var(--border-subtle)] pt-2.5 text-[11px]">
            <button
              v-if="isWeekly"
              type="button"
              :disabled="!hasRestDays"
              class="cursor-pointer font-medium text-[var(--danger)] enabled:hover:underline disabled:cursor-default disabled:opacity-40"
              @click="removeAllRestDays(openEntry.id)"
            >
              移除所有休整日
            </button>
            <button
              v-else
              type="button"
              class="cursor-pointer font-medium text-[var(--danger)] hover:underline"
              @click="deleteEntry(openEntry.id)"
            >
              清空该日任务
            </button>
            <button
              type="button"
              class="ez-press cursor-pointer rounded-lg bg-[var(--accent)] px-3.5 py-1.5 font-semibold text-[var(--accent-fg)]"
              @click="showPopover()"
            >
              收起
            </button>
          </div>
        </div>
      </Transition>

      <!-- Floating dragged day card while trimming -->
      <div
        v-if="trimDrag"
        class="pointer-events-none fixed top-0 left-0 z-[9999] flex items-center gap-2 rounded-xl border-2 px-3 py-2 text-xs font-bold shadow-2xl backdrop-blur-md"
        :class="
          trimDrag.outside
            ? 'border-[var(--danger)] bg-[var(--danger)] text-white'
            : 'border-[var(--block-weekly)] bg-[var(--bg-surface)] text-[var(--text-primary)]'
        "
        :style="{ transform: `translate3d(${trimDrag.x - 70}px, ${trimDrag.y - 22}px, 0) scale(1.04)` }"
      >
        <Trash2 v-if="trimDrag.outside" class="h-3.5 w-3.5" />
        <span>{{ trimDrag.label }}</span>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.slot-insert::before {
  content: '';
  position: absolute;
  inset: -4px 0 auto;
  height: 2px;
  border-radius: 1px;
  background: var(--accent);
  pointer-events: none;
}

.schedule-popover.ios-pop-enter-from,
.schedule-popover.ios-pop-leave-to {
  transform: scale(0.97, 0.85);
}
.schedule-popover.ios-pop-leave-active {
  pointer-events: none;
}
@media (prefers-reduced-motion: reduce) {
  .schedule-popover.ios-pop-enter-active,
  .schedule-popover.ios-pop-leave-active {
    transition: none;
  }
}
</style>
