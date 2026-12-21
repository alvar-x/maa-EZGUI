<script setup lang="ts">
import { computed, onActivated, onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import { appState } from '@/core/state'
import { api } from '@/api/client'
import IosSelect from '@/components/IosSelect.vue'
import type { RunSummary } from '@/core/types'
import {
  combinations, depotPulls, download, filterAndSortOperators, recentRecognitions, recruitFloor, unownedPredicate,
  type Catalog, type OperatorSort, type Profession, type Recognition, type SortDirection,
} from './model'
import { ChevronDown } from 'lucide-vue-next'
import RarityStars from './RarityStars.vue'
import ResourceIcon from './ResourceIcon.vue'
import TaskActions from './TaskActions.vue'
import pioneerIcon from '@/assets/arknights/class-pioneer.png'
import warriorIcon from '@/assets/arknights/class-warrior.png'
import tankIcon from '@/assets/arknights/class-tank.png'
import sniperIcon from '@/assets/arknights/class-sniper.png'
import casterIcon from '@/assets/arknights/class-caster.png'
import medicIcon from '@/assets/arknights/class-medic.png'
import supportIcon from '@/assets/arknights/class-support.png'
import specialIcon from '@/assets/arknights/class-special.png'
import goldPermit from '@/assets/headhunting-permit-gold.svg'
import elite0Icon from '@/assets/arknights/elite-0.png'
import elite1Icon from '@/assets/arknights/elite-1.png'
import elite2Icon from '@/assets/arknights/elite-2.png'
import potential1Icon from '@/assets/arknights/potential-1.png'
import potential2Icon from '@/assets/arknights/potential-2.png'
import potential3Icon from '@/assets/arknights/potential-3.png'
import potential4Icon from '@/assets/arknights/potential-4.png'
import potential5Icon from '@/assets/arknights/potential-5.png'
import potential6Icon from '@/assets/arknights/potential-6.png'

const ELITE_ICONS: Record<number, string> = {
  0: elite0Icon,
  1: elite1Icon,
  2: elite2Icon,
}
const recruitDurationOptions = [
  { value: 'long', label: '9 小时 · 3–6 星' },
  { value: 'short', label: '3:50 · 1–4 星' },
]
const POTENTIAL_ICONS: Record<number, string> = {
  1: potential1Icon,
  2: potential2Icon,
  3: potential3Icon,
  4: potential4Icon,
  5: potential5Icon,
  6: potential6Icon,
}
const CURRENCY_ITEMS = [
  { id: '4001', fallbackName: '龙门币' },
  { id: '4003', fallbackName: '合成玉' },
  { id: '4002', fallbackName: '至纯源石' },
] as const
const CURRENCY_ID_SET = new Set<string>(CURRENCY_ITEMS.map((c) => c.id))

function eliteIconUrl(elite?: number) {
  const clamped = Math.max(0, Math.min(2, Math.trunc(elite ?? 0)))
  return ELITE_ICONS[clamped] ?? elite0Icon
}

function potentialIconUrl(potential?: number) {
  const clamped = Math.max(1, Math.min(6, Math.trunc(potential ?? 1)))
  return POTENTIAL_ICONS[clamped] ?? potential1Icon
}

function formatNumber(value: number | undefined) {
  return typeof value === 'number' && Number.isFinite(value) ? value.toLocaleString('zh-CN') : '—'
}
const props = defineProps<{ catalog: Catalog; recruit: boolean }>()
const kind = ref(props.recruit ? 'Recruit' : 'Depot')
const title = computed(() =>
  kind.value === 'Recruit' ? '公招标签识别' : kind.value === 'Depot' ? '仓库材料识别' : '干员练度识别',
)
const params = computed<Record<string, unknown>>(() =>
  props.recruit
    ? { times: 0, select: [], confirm: [], refresh: false, set_time: false, expedite: false }
    : {},
)
const runs = ref<RunSummary[]>([]),
  current = ref(''),
  latestRunAt = ref<number | null>(null),
  note = ref(''),
  data = ref<Recognition>(),
  query = ref('')
const selected = ref<string[]>([]),
  short = ref(false)
const tags = computed(() => Array.from(new Set(props.catalog.operators.flatMap((o) => o.tags))))
const roster = ref<Recognition['operators']>()
const isUnowned = computed(() => unownedPredicate(roster.value))
const results = computed(() =>
  combinations(props.catalog.operators, selected.value, short.value).map((item) => ({
    ...item,
    unownedCount: item.matches.filter(isUnowned.value).length,
  })),
)

const cache = new Map<string, Promise<Recognition>>()
function recognition(id: string) {
  const cached = cache.get(id)
  if (cached) return cached
  const request = api.recognition(id).catch((error) => {
    cache.delete(id)
    throw error
  })
  cache.set(id, request)
  return request
}

const historyControl = ref<HTMLElement>()
const historyButton = ref<HTMLButtonElement>()
const historyOpen = ref(false)
const historyNote = ref('')
const recent = ref<{ id: string; time: string; tags: string[]; floor: number; issue: string }[]>([])
let historySerial = 0

function formatTime(timestamp: number) {
  const d = new Date(timestamp)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

async function loadHistory(history?: RunSummary[]) {
  const seq = ++historySerial
  historyNote.value = recent.value.length ? '' : '正在读取识别记录…'
  try {
    const runs = history ?? (await api.listRuns(50)).runs
    if (seq !== historySerial) return
    const [box] = recentRecognitions(runs, 'OperBox')
    const recruits = recentRecognitions(runs, 'Recruit')
    const ids = new Set([box?.id, ...recruits.map((r) => r.id)])
    for (const id of cache.keys()) if (!ids.has(id)) cache.delete(id)

    const ownership = box ? recognition(box.id).catch(() => undefined) : undefined
    void Promise.resolve(ownership).then((result) => {
      if (seq === historySerial) roster.value = result?.sim ? undefined : result?.operators
    })
    const rows = await Promise.all(recruits.map(async (run) => {
      const result = await recognition(run.id).catch(() => undefined)
      const tags = result?.sim ? [] : result?.tags ?? []
      return {
        id: run.id,
        time: formatTime(run.finishedAt ?? run.createdAt),
        tags,
        floor: recruitFloor(props.catalog.operators, tags),
        issue: !result ? '读取失败' : result.sim ? '模拟运行' : tags.length ? '' : '未识别到标签',
      }
    }))
    if (seq !== historySerial) return
    recent.value = rows
    historyNote.value = rows.length ? '' : '暂无成功的公招识别记录'
  } catch (error) {
    if (seq === historySerial) historyNote.value = String(error)
  }
}

function closeOutside(event: Event) {
  if (!historyControl.value?.contains(event.target as Node)) historyOpen.value = false
}
function handleEscape(event: KeyboardEvent) {
  if (event.key === 'Escape') closeHistory()
}
function closeHistory() {
  historyOpen.value = false
  historyButton.value?.focus()
}
function chooseHistory(tags: string[], time: string) {
  selected.value = tags.slice(0, 5)
  note.value = time + ' · ' + selected.value.join(' / ')
  closeHistory()
}
watch(historyOpen, (open, _, onCleanup) => {
  if (!open) return
  void loadHistory()
  document.addEventListener('keydown', handleEscape)
  document.addEventListener('pointerdown', closeOutside)
  document.addEventListener('focusin', closeOutside)
  onCleanup(() => {
    document.removeEventListener('keydown', handleEscape)
    document.removeEventListener('pointerdown', closeOutside)
    document.removeEventListener('focusin', closeOutside)
  })
})
let active = false
function refreshActiveTool() {
  if (!active) return
  // Updating the history must not apply a run's tags over a manual selection.
  if (props.recruit) void loadHistory()
  else void refresh('')
}
onActivated(() => {
  active = true
  refreshActiveTool()
})
watch(() => appState.navigationRefreshTick, refreshActiveTool)
onDeactivated(() => {
  active = false
  pullsOpen.value = false
  historyOpen.value = false
})

function toggle(tag: string) {
  if (selected.value.includes(tag)) selected.value = selected.value.filter((t) => t !== tag)
  else if (selected.value.length < 5) selected.value.push(tag)
}
const permits = computed(() => depotPulls(data.value?.depot))
const pullsPill = ref<HTMLElement>()
const pullsTip = ref<HTMLElement>()
const pullsOpen = ref(false)
const pullsPosition = ref({ left: '0px', top: '0px' })

function positionPullsTip() {
  if (!pullsPill.value || !pullsTip.value) return
  const { left, width, top, bottom } = pullsPill.value.getBoundingClientRect()
  const tip = pullsTip.value.getBoundingClientRect()
  const pad = 8
  const x = left + (width - tip.width) / 2
  const y = top >= tip.height + 2 * pad ? top - tip.height - pad : bottom + pad
  pullsPosition.value = {
    left: Math.max(pad, Math.min(x, document.documentElement.clientWidth - tip.width - pad)) + 'px',
    top: Math.max(pad, Math.min(y, window.innerHeight - tip.height - pad)) + 'px',
  }
}

function hidePullsTip() {
  if (!pullsPill.value?.matches(':hover, :focus')) pullsOpen.value = false
}
watch(pullsOpen, (open, _, onCleanup) => {
  if (!open) return
  positionPullsTip()
  window.addEventListener('resize', positionPullsTip)
  window.addEventListener('scroll', positionPullsTip, true)
  onCleanup(() => {
    window.removeEventListener('resize', positionPullsTip)
    window.removeEventListener('scroll', positionPullsTip, true)
  })
}, { flush: 'post' })

const currencies = computed(() => {
  const depot = data.value?.depot || {}
  return CURRENCY_ITEMS.map((item) => ({
    id: item.id,
    name: props.catalog.items[item.id] || item.fallbackName,
    source: data.value?.exactCurrencies?.includes(item.id) ? '主界面精确识别' : '仓库识别',
    count: typeof depot[item.id] === 'number' ? depot[item.id] : undefined,
  }))
})
const materials = computed(() =>
  Object.entries(data.value?.depot || {})
    .filter(([id]) => !CURRENCY_ID_SET.has(id))
    .map(([id, count]) => ({
      id,
      count,
      name: props.catalog.items[id] || id,
    })),
)
const filtered = computed(() =>
  materials.value.filter((m) => m.name.includes(query.value) || m.id.includes(query.value)),
)
const professions = [
  { key: 'PIONEER', label: '先锋', icon: pioneerIcon },
  { key: 'WARRIOR', label: '近卫', icon: warriorIcon },
  { key: 'TANK', label: '重装', icon: tankIcon },
  { key: 'SNIPER', label: '狙击', icon: sniperIcon },
  { key: 'CASTER', label: '术师', icon: casterIcon },
  { key: 'MEDIC', label: '医疗', icon: medicIcon },
  { key: 'SUPPORT', label: '辅助', icon: supportIcon },
  { key: 'SPECIAL', label: '特种', icon: specialIcon },
] as const
const sortOptions = [
  { key: 'level', label: '等级' },
  { key: 'rarity', label: '稀有度' },
  { key: 'obtained', label: '获取时间' },
] as const
const profession = ref<Profession>('ALL')
const operatorSort = ref<OperatorSort>('level')
const direction = ref<SortDirection>('desc')
function selectSort(key: OperatorSort) {
  direction.value = operatorSort.value === key && direction.value === 'desc' ? 'asc' : 'desc'
  operatorSort.value = key
}
const totalOwned = computed(() => data.value?.operators?.length ?? 0)
const visibleOwned = computed(() =>
  filterAndSortOperators(data.value?.operators ?? [], props.catalog, query.value, profession.value, operatorSort.value, direction.value),
)
const output = computed(() => (kind.value === 'Depot' ? data.value?.depot : data.value?.operators))
let timer: number,
  serial = 0
function reset() {
  pullsOpen.value = false
  clearTimeout(timer)
  serial++
  data.value = undefined
  latestRunAt.value = null
  note.value = ''
}
watch(
  kind,
  () => {
    query.value = ''
    current.value = ''
    runs.value = []
    if (!props.recruit) {
      void refresh('')
    }
  },
)
onBeforeUnmount(reset)
async function refresh(id: string) {
  reset()
  const seq = serial
  current.value = id
  note.value = '正在读取最近一次识别结果…'
  try {
    const history = (await api.listRuns(50)).runs
    if (seq !== serial) return
    runs.value = history.filter(
      (r) => r.id === id || r.taskName === title.value || r.steps?.some((s) => s.taskType === kind.value),
    )
    let targetId = id
    if (!targetId) {
      const active = runs.value.find((r) => r.status === 'running' || r.status === 'queued')
      const latestSucceeded = runs.value.find((r) => r.status === 'succeeded')
      const chosen = active ?? latestSucceeded ?? runs.value[0]
      if (!chosen) {
        note.value = '暂无识别记录，点击上方「运行一次」开始识别'
        return
      }
      targetId = chosen.id
      current.value = targetId
    }
    const run = history.find((r) => r.id === targetId)
    if (run?.status === 'queued' || run?.status === 'running') {
      latestRunAt.value = run.createdAt
      note.value = run.status === 'queued' ? '等待设备…' : '识别中…'
      timer = window.setTimeout(() => refresh(targetId), 3000)
      return
    }
    if (!run) {
      note.value = '该记录已超出最近 50 次运行范围'
      return
    }
    latestRunAt.value = run.finishedAt ?? run.createdAt
    if (run.status !== 'succeeded') {
      note.value = '最近一次运行未成功 · ' + run.status
      return
    }
    if (props.recruit) void loadHistory(history)
    const result = await (props.recruit ? recognition(targetId) : api.recognition(targetId))
    if (seq !== serial) return
    if (result.sim) {
      note.value = '模拟运行没有真实识别数据'
      return
    }
    data.value = result
    if (props.recruit && result.tags?.length) {
      selected.value = result.tags.slice(0, 5)
      note.value = '识别标签 · ' + result.tags.join(' / ')
    } else
      note.value =
        !props.recruit && output.value
          ? `最近一次识别 · ${new Date(latestRunAt.value).toLocaleString()}`
          : '最近一次记录没有对应的完整结果，请检查任务类型、日志或核心版本'
  } catch (e) {
    if (seq === serial) note.value = String(e)
  }
}
</script>
<template>
  <div class="space-y-4">
    <div class="row">
      <h2 class="mr-auto">{{ title }}</h2>
      <template v-if="!recruit"
        ><button :aria-pressed="kind === 'Depot'" @click="kind = 'Depot'">仓库材料</button
        ><button :aria-pressed="kind === 'OperBox'" @click="kind = 'OperBox'">干员练度</button></template
      >
    </div>
    <p class="hint">
      {{
        recruit
          ? '运行前若未启动虚拟机或游戏将自动开启。仅计算公招标签，不设置时长、不刷新、不确认招募；也可以直接在下方手选标签。'
          : '运行前若未启动虚拟机或游戏将自动开启。MAA 将进入对应页面翻页识别，完成后自动展示最近一次结果。'
      }}
    </p>
    <TaskActions :key="kind" :kind="kind" :title="title" :params="params" :sim="catalog.sim" @run="refresh" />
    <div v-if="!recruit" class="ez-card-subtle flex flex-wrap items-center justify-between gap-2 p-3">
      <p role="status" class="hint">{{ note || '暂无识别记录' }}</p>
      <button @click="refresh('')">刷新最近结果</button>
    </div>
    <div v-else class="ez-card-subtle flex flex-wrap items-center justify-between gap-2 p-3">
      <p role="status" class="hint">{{ note || '选择历史识别记录，或在下方手选标签' }}</p>
      <div ref="historyControl" class="relative ml-auto">
        <button ref="historyButton" :aria-expanded="historyOpen" @click="historyOpen = !historyOpen">
          选择近 10 次识别 <ChevronDown class="inline size-4" aria-hidden="true" />
        </button>
        <div v-if="historyOpen" class="history-menu" role="group" aria-label="最近公招识别">
          <p v-if="historyNote" class="hint p-2" role="status">{{ historyNote }}</p>
          <button
            v-for="row in recent"
            :key="row.id"
            class="history-row"
            :disabled="!!row.issue"
            @click="chooseHistory(row.tags, row.time)"
          >
            <span class="flex items-center justify-between gap-2">
              <RarityStars v-if="!row.issue" :rarity="row.floor" />
              <span v-else>{{ row.issue }}</span>
              <span class="hint tabular-nums">{{ row.time }}</span>
            </span>
            {{ row.tags.join(' / ') }}
          </button>
        </div>
      </div>
    </div>
    <template v-if="recruit">
      <div class="row">
        <b class="mr-auto">标签组合 · {{ selected.length }} / 5</b><button @click="selected = []">清空</button
        ><IosSelect
          :model-value="short ? 'short' : 'long'"
          :options="recruitDurationOptions"
          aria-label="招募时长"
          @update:model-value="(v) => (short = v === 'short')"
        />
      </div>
      <p v-if="!tags.length">缺少本地 recruitment.json，无法计算组合。</p>
      <div class="row">
        <button
          v-for="tag in tags"
          :key="tag"
          :aria-pressed="selected.includes(tag)"
          :disabled="selected.length === 5 && !selected.includes(tag)"
          @click="toggle(tag)"
        >
          {{ tag }}
        </button>
      </div>
      <p class="hint">
        按国服资源计算 1–3 个标签的组合，优先显示最低星级高的组合。假设标签全部保留，实际可能掉签。
      </p>
      <p v-if="selected.length && !results.length">当前时长没有匹配的组合。</p>
      <details v-for="item in results" :key="item.tags.join()" class="ez-card-subtle p-3">
        <summary class="cursor-pointer">
          <b class="mr-2 whitespace-nowrap"><RarityStars class="floor" :rarity="item.floor" /> 起</b>
          {{ item.tags.join(' + ') }} · {{ item.matches.length }} 人
          <span v-if="item.unownedCount" class="new-badge" :title="`含 ${item.unownedCount} 名未拥有干员`">NEW</span>
        </summary>
        <div class="mt-3 grid grid-cols-[repeat(auto-fill,minmax(154px,1fr))] gap-2">
          <div v-for="o in item.matches" :key="o.id" class="flex items-center gap-2">
            <ResourceIcon kind="avatar" :id="o.id" />
            <div>
              {{ o.name }}<span v-if="isUnowned(o)" class="new-badge mini" title="未拥有干员">NEW</span>
              <div><RarityStars :rarity="o.rarity" /></div>
            </div>
          </div>
        </div>
      </details>
    </template>
    <template v-else-if="output">
      <div class="row">
        <input v-model.trim="query" class="flex-1" placeholder="按名称或 ID 筛选" /><button
          @click="download(kind + '-' + current, output)"
        >
          导出全部 JSON
        </button>
      </div>
      <div v-if="kind === 'Depot'" class="space-y-2.5">
        <div class="ez-card-subtle flex flex-wrap items-center justify-between gap-2 px-3 py-2">
          <span class="text-sm font-semibold text-[var(--text-primary)]">仓库材料 · {{ filtered.length }}</span>
          <div class="flex flex-wrap items-center gap-3">
            <span
              ref="pullsPill"
              class="currency-pill cursor-help rounded-md focus-visible:outline-2 focus-visible:outline-[var(--accent)]"
              tabindex="0"
              role="group"
              :aria-label="`抽数 ${formatNumber(permits.pulls)}，十连寻访凭证 ${formatNumber(permits.tenPulls)} 张，寻访凭证 ${formatNumber(permits.singlePulls)} 张`"
              @mouseenter="pullsOpen = true"
              @mouseleave="hidePullsTip"
              @focus="pullsOpen = true"
              @blur="hidePullsTip"
              @keydown.esc="pullsOpen = false"
            >
              <img :src="goldPermit" alt="" class="h-auto w-6" />
              <span class="currency-value">{{ formatNumber(permits.pulls) }}</span>
            </span>
            <Teleport to="body">
              <div v-if="pullsOpen" ref="pullsTip" class="pulls-tip currency-value" :style="pullsPosition" aria-hidden="true">
                <span class="currency-pill">
                  <ResourceIcon kind="items" id="7004" size="sm" />: {{ formatNumber(permits.tenPulls) }}
                </span>
                <span class="currency-pill border-l border-[var(--border-subtle)] pl-3">
                  <ResourceIcon kind="items" id="7003" size="sm" />: {{ formatNumber(permits.singlePulls) }}
                </span>
              </div>
            </Teleport>
            <div
              v-for="c in currencies"
              :key="c.id"
              class="currency-pill"
              :title="`${c.name}：${formatNumber(c.count)} · ${c.source}`"
              :aria-label="`${c.name} ${formatNumber(c.count)} · ${c.source}`"
            >
              <ResourceIcon kind="items" :id="c.id" size="sm" />
              <span class="currency-value">{{ formatNumber(c.count) }}</span>
            </div>
          </div>
        </div>
        <div class="max-h-[64vh] overflow-auto pr-0.5">
          <div class="depot-grid">
            <div
              v-for="m in filtered"
              :key="m.id"
              class="depot-tile"
              :title="`${m.name} (${m.id}) · ${formatNumber(m.count)}`"
              :aria-label="`${m.name} ${m.count}`"
            >
              <ResourceIcon kind="items" :id="m.id" size="full" />
              <span class="depot-count">{{ m.count }}</span>
            </div>
          </div>
          <p v-if="!filtered.length" class="hint py-4 text-center">没有匹配的材料</p>
        </div>
      </div>
      <div v-else class="space-y-2.5">
        <div class="ez-card-subtle flex flex-wrap items-center justify-between gap-2 px-3 py-2">
          <div class="oper-controls" role="group" aria-label="干员排序">
            <span class="pr-2 text-sm font-semibold text-[var(--text-primary)]">
              干员 · {{ visibleOwned.length }}<template v-if="query || profession !== 'ALL'"> / {{ totalOwned }}</template>
            </span>
            <button
              v-for="option in sortOptions"
              :key="option.key"
              :aria-pressed="operatorSort === option.key"
              :title="option.key === 'obtained' ? '按干员识别顺序排列，再次点击切换升/降序' : undefined"
              @click="selectSort(option.key)"
            >
              {{ option.label }}
              <template v-if="operatorSort === option.key">
                <ChevronDown :size="14" :stroke-width="3" :class="{ 'rotate-180': direction === 'asc' }" aria-hidden="true" />
                <span class="sr-only">{{ direction === 'desc' ? '降序' : '升序' }}</span>
              </template>
            </button>
          </div>
          <div class="oper-controls professions" role="group" aria-label="职业筛选">
            <button title="全部职业" aria-label="全部职业" :aria-pressed="profession === 'ALL'" @click="profession = 'ALL'">
              ALL
            </button>
            <button
              v-for="item in professions"
              :key="item.key"
              :title="item.label"
              :aria-label="item.label"
              :aria-pressed="profession === item.key"
              @click="profession = profession === item.key ? 'ALL' : item.key"
            >
              <img :src="item.icon" alt="" width="23" height="23" />
            </button>
          </div>
        </div>
        <div class="max-h-[64vh] overflow-auto pr-0.5">
          <div class="oper-grid">
            <div
              v-for="o in visibleOwned"
              :key="o.id"
              class="oper-card"
              :title="`${o.name || o.id} · ${o.rarity ?? '—'} 星 精${o.elite ?? '—'} Lv.${o.level ?? '—'} 潜${o.potential ?? '—'}`"
            >
              <ResourceIcon kind="avatar" :id="o.id" size="lg" />
              <div class="oper-meta">
                <RarityStars :rarity="o.rarity" />
                <div class="oper-stats">
                  <img
                    class="oper-badge oper-elite"
                    :src="eliteIconUrl(o.elite)"
                    :alt="`精${o.elite ?? 0}`"
                    loading="lazy"
                    decoding="async"
                  />
                  <span class="oper-level">Lv.{{ o.level ?? '—' }}</span>
                  <img
                    class="oper-badge oper-potential"
                    :src="potentialIconUrl(o.potential)"
                    :alt="`潜能${o.potential ?? 1}`"
                    loading="lazy"
                    decoding="async"
                  />
                </div>
              </div>
              <span class="oper-name">{{ o.name || o.id }}</span>
            </div>
          </div>
          <p v-if="!visibleOwned.length" class="hint py-4 text-center">没有匹配的干员</p>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
.history-menu {
  position: absolute;
  z-index: 20;
  top: calc(100% + 0.4rem);
  right: 0;
  width: min(26rem, 72vw);
  max-height: min(24rem, 45vh);
  overflow: auto;
  overscroll-behavior: contain;
  padding: 0.35rem;
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-control);
  box-shadow: 0 10px 30px #02061730;
}
.history-row {
  display: block;
  width: 100%;
  white-space: normal;
  text-align: left;
  padding: 0.6rem;
  border-color: transparent;
  background: transparent;
  color: var(--text-primary);
}
.history-row:hover, .history-row:focus-visible {
  background: var(--bg-surface-subtle);
  border-color: var(--accent);
}
.floor { font-size: 0.95rem; }
.new-badge {
  display: inline-block;
  margin-left: 0.45rem;
  padding: 0 0.15em;
  font: italic 1000 0.95rem/1.35 system-ui, sans-serif;
  color: #ef333c;
  -webkit-text-stroke: 2px #fde047;
  paint-order: stroke fill;
  text-shadow: -1px 0 #facc15, 1px 0 #facc15, 0 -1px #facc15, 0 1px #facc15, 0 1px 6px #f9731680;
}
.new-badge.mini { font-size: 0.68rem; margin-left: 0.25rem; }
@media (prefers-reduced-motion: no-preference) {
  summary .new-badge { animation: sparkle 3s ease-in-out infinite; }
}
@keyframes sparkle {
  0%, 60%, 100% { filter: none; }
  75% { filter: brightness(1.15) drop-shadow(0 0 4px #fbbf24aa); }
}
.currency-pill {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
}
.currency-value {
  font-size: 0.875rem;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  color: var(--text-primary);
}
.pulls-tip {
  position: fixed;
  z-index: 9990;
  pointer-events: none;
  display: flex;
  flex-wrap: wrap;
  gap: 0.75rem;
  padding: 0.5rem 0.75rem;
  width: max-content;
  max-width: calc(100vw - 16px);
  max-height: calc(100vh - 16px);
  overflow-wrap: anywhere;
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-control);
  box-shadow: var(--shadow-popover);
}
.depot-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(64px, 1fr));
  gap: 0.5rem;
}
.depot-tile {
  position: relative;
  aspect-ratio: 1;
  user-select: none;
}
.depot-count {
  position: absolute;
  right: 3px;
  bottom: 3px;
  padding: 0 4px;
  min-width: 1.25rem;
  line-height: 1.3;
  text-align: right;
  font-size: 0.72rem;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  color: #fff;
  background: rgba(15, 23, 42, 0.82);
  border-radius: 5px;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.3);
  pointer-events: none;
}
.oper-controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  min-width: 0;
  gap: 4px;
}
.oper-controls button {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 2px;
  height: 32px;
  padding: 0 8px;
  border: 0;
  border-radius: 2px;
  background: transparent;
  color: var(--text-secondary);
  font-weight: 600;
  white-space: nowrap;
}
.oper-controls button:not(:first-child)::before {
  content: '';
  position: absolute;
  left: -2px;
  height: 16px;
  border-left: 1px solid var(--border-strong);
}
.oper-controls button[aria-pressed='true'] {
  color: var(--accent);
  background: transparent;
}
.professions button {
  padding: 0 4px;
}
.professions button[aria-pressed='true'] {
  background: var(--accent-soft);
  box-shadow: inset 0 -2px var(--accent);
}
.oper-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(112px, 1fr));
  gap: 0.5rem;
}
.oper-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.3rem;
  padding: 0.5rem 0.375rem 0.4rem;
  border-radius: var(--radius-control);
  background: var(--bg-surface-subtle);
  border: 1px solid var(--border-subtle);
}
.oper-meta {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0.15rem;
  width: 100%;
}
.oper-stats {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 0.25rem;
  width: 100%;
}
.oper-badge {
  flex: none;
  object-fit: contain;
  filter: drop-shadow(0 0.5px 1.2px rgba(15, 23, 42, 0.45));
}
.oper-elite {
  height: 1rem;
  width: auto;
  max-width: 1.35rem;
}
.oper-potential {
  width: 1rem;
  height: 1rem;
}
.oper-level {
  font-size: 0.75rem;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  line-height: 1;
  white-space: nowrap;
  color: var(--text-primary);
}
.oper-name {
  width: 100%;
  text-align: center;
  font-size: 0.72rem;
  line-height: 1.2;
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
@media (max-width: 480px) {
  .depot-grid {
    grid-template-columns: repeat(auto-fill, minmax(54px, 1fr));
    gap: 0.375rem;
  }
  .oper-grid {
    grid-template-columns: repeat(auto-fill, minmax(98px, 1fr));
    gap: 0.375rem;
  }
}
</style>
