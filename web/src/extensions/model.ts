import type { RunSummary, SingleTask, StepDefinition, StepInstance, VisualTaskPayload } from '@/core/types'

function extensionStep(def: StepDefinition, params: Record<string, unknown>): StepInstance {
  return {
    id: 'ext-' + def.id,
    definitionId: def.id,
    definitionVersion: def.version,
    enabled: true,
    params: { ...Object.fromEntries(def.fields.map((field) => [field.key, field.default])), ...params },
  }
}

function savedClientType(tasks: SingleTask[]) {
  // The library returns the most recently updated tasks first.
  for (const task of tasks) {
    if (task.archived || task.ephemeral) continue
    const step = task.visual?.steps.find((s) => s.enabled && s.definitionId === 'StartUp')
    const client = step?.params.client_type
    if (typeof client === 'string' && client.trim()) return client
  }
}

export function buildExtensionVisualPayload(
  def: StepDefinition,
  params: Record<string, unknown>,
  { autoStart = true, schemas, tasks }: { autoStart?: boolean; schemas: StepDefinition[]; tasks: SingleTask[] },
): VisualTaskPayload {
  const steps = [extensionStep(def, params)]
  if (autoStart && def.id !== 'StartUp') {
    const startup = schemas.find((s) => s.id === 'StartUp')
    if (!startup) throw Error('找不到开始唤醒任务定义，请刷新页面')
    const step = extensionStep(startup, { start_game_enabled: true })
    step.params.client_type = savedClientType(tasks) ?? step.params.client_type ?? 'Bilibili'
    steps.unshift(step)
  }
  return { schemaVersion: 2, postAction: 'release', steps }
}

export interface Operator {
  id: string
  name: string
  rarity: number
  tags: string[]
}
export interface Catalog {
  sim: boolean
  operators: Operator[]
  items: Record<string, string>
  games: Record<string, string>
  professions?: Record<string, string>
  sortIndex?: Record<string, number>
}
export interface Recognition {
  sim: boolean
  depot?: Record<string, number>
  exactCurrencies?: string[]
  operators?: { name: string; id: string; elite: number; level: number; potential: number; rarity: number }[]
  tags?: string[]
}
export type Profession = 'ALL' | 'PIONEER' | 'WARRIOR' | 'TANK' | 'SNIPER' | 'CASTER' | 'MEDIC' | 'SUPPORT' | 'SPECIAL'
export type OperatorSort = 'level' | 'rarity' | 'obtained'
export type SortDirection = 'desc' | 'asc'

export function filterAndSortOperators(
  operators: NonNullable<Recognition['operators']>,
  catalog: Pick<Catalog, 'professions' | 'sortIndex'>,
  query = '',
  profession: Profession = 'ALL',
  sort: OperatorSort = 'level',
  direction: SortDirection = 'desc',
) {
  const search = query.trim().toLowerCase()
  const visible = operators.filter((o) =>
    (profession === 'ALL' || catalog.professions?.[o.id] === profession) &&
    (!search || o.name?.toLowerCase().includes(search) || o.id?.toLowerCase().includes(search)),
  )
  // OperBox supplies scan order, without acquisition timestamps.
  if (sort === 'obtained') return direction === 'desc' ? visible : visible.reverse()

  const sign = direction === 'desc' ? -1 : 1
  return visible.sort((a, b) => {
    const training = (a.elite ?? 0) - (b.elite ?? 0) || (a.level ?? 0) - (b.level ?? 0)
    const rarity = (a.rarity ?? 0) - (b.rarity ?? 0)
    const primary = sort === 'level' ? training || rarity : rarity || training
    return sign * (primary ||
      (a.potential ?? 0) - (b.potential ?? 0) ||
      (catalog.sortIndex?.[a.id] ?? 0) - (catalog.sortIndex?.[b.id] ?? 0) ||
      (a.id || a.name || '').localeCompare(b.id || b.name || ''))
  })
}

export function depotPulls(depot?: Recognition['depot']) {
  const tenPulls = depot?.['7004'] ?? 0
  const singlePulls = depot?.['7003'] ?? 0
  return { tenPulls, singlePulls, pulls: tenPulls * 10 + singlePulls }
}

export function download(name: string, data: unknown) {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }))
  a.download = name + '.json'
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 1000)
}
export function combinations(pool: Operator[], selected: string[], short: boolean) {
  const results: { tags: string[]; matches: Operator[]; floor: number }[] = []
  function add(tags: string[], start: number) {
    if (tags.length) {
      const matches = pool
        .filter(
          (op) =>
            (short ? op.rarity <= 4 : op.rarity >= 3) &&
            (op.rarity !== 6 || tags.includes('高级资深干员')) &&
            tags.every((t) => op.tags.includes(t)),
        )
        .sort((a, b) => b.rarity - a.rarity)
      if (matches.length) results.push({ tags, matches, floor: matches[matches.length - 1].rarity })
    }
    if (tags.length < 3) for (let i = start; i < selected.length; i++) add([...tags, selected[i]], i + 1)
  }
  add([], 0)
  return results.sort(
    (a, b) => b.floor - a.floor || a.matches.length - b.matches.length || a.tags.length - b.tags.length,
  )
}

export function findSavedTask(tasks: SingleTask[], title: string) {
  return tasks.find((task) => task.name === title && !task.archived && !task.ephemeral)
}

export function recentRecognitions(runs: RunSummary[], kind: 'Recruit' | 'OperBox') {
  const title = kind === 'Recruit' ? '公招标签识别' : '干员练度识别'
  return runs
    .filter((run) => run.status === 'succeeded' &&
      (run.taskName === title || run.steps?.some((step) => step.taskType === kind)))
    .sort((a, b) => b.createdAt - a.createdAt)
    .slice(0, kind === 'Recruit' ? 10 : 1)
}

export function recruitFloor(pool: Operator[], tags: string[]) {
  return combinations(pool, tags, false)[0]?.floor ?? 3
}

export function unownedPredicate(operators: Recognition['operators'] = []) {
  const ownedIds = new Set(operators.map((o) => o.id).filter(Boolean))
  const ownedNames = new Set(operators.map((o) => o.name).filter(Boolean))
  const known = ownedIds.size > 0 || ownedNames.size > 0
  return (op: Operator) => known && !ownedIds.has(op.id) && !ownedNames.has(op.name)
}
