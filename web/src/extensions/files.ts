export interface Room {
  operators: string[]
  skip: boolean
  autofill: boolean
  product?: string
}
export interface Plan {
  name: string
  period: string[][]
  rooms: Record<string, Room[]>
}
export interface Schedule {
  title: string
  plans: Plan[]
}
export const facilities: Record<string, [string, string, number, number]> = {
  trading: ['贸易站', 'Trade', 3, 3],
  manufacture: ['制造站', 'Mfg', 5, 3],
  power: ['发电站', 'Power', 3, 1],
  control: ['控制中枢', 'Control', 1, 5],
  meeting: ['会客室', 'Reception', 1, 2],
  hire: ['办公室', 'Office', 1, 1],
  dormitory: ['宿舍', 'Dorm', 4, 5],
  processing: ['加工站', 'Processing', 1, 1],
  training: ['训练室', 'Training', 1, 2],
}
function object(x: unknown): x is Record<string, unknown> {
  return !!x && typeof x === 'object' && !Array.isArray(x)
}
export function newPlan(i: number): Plan {
  return { name: '方案 ' + i, period: [], rooms: {} }
}
export function normalize(x: unknown): Schedule {
  if (!object(x) || !Array.isArray(x.plans) || !x.plans.length || x.plans.length > 100)
    throw Error('plans 需包含 1 到 100 个方案')
  x.title ??= '自定义排班'
  if (typeof x.title !== 'string') throw Error('标题格式错误')
  x.plans.forEach((p, i) => {
    const err = Error('方案 ' + (i + 1) + ' 的名称、时段或房间格式错误')
    if (!object(p) || !object(p.rooms)) throw err
    p.name ??= '方案 ' + (i + 1)
    p.period ??= []
    if (typeof p.name !== 'string' || !Array.isArray(p.period)) throw err
    for (const pair of p.period) {
      if (
        !Array.isArray(pair) ||
        pair.length !== 2 ||
        pair.some((t) => typeof t !== 'string' || !/^([01]?\d|2[0-3]):[0-5]\d$/.test(t))
      )
        throw err
      for (let k = 0; k < 2; k++) pair[k] = pair[k].padStart(5, '0')
    }
    for (const [key, rooms] of Object.entries(p.rooms)) {
      if (!Object.hasOwn(facilities, key) || !Array.isArray(rooms) || rooms.length > facilities[key][2])
        throw Error('不支持的房间或数量超限：' + key)
      for (const room of rooms) {
        if (!object(room)) throw err
        room.operators ??= []
        room.skip ??= false
        room.autofill ??= false
        if (
          !Array.isArray(room.operators) ||
          room.operators.some((s) => typeof s !== 'string' || !s.trim()) ||
          ['skip', 'autofill', 'sort'].some((k) => k in room && typeof room[k] !== 'boolean')
        )
          throw err
      }
    }
  })
  return x as unknown as Schedule
}
export function contains([a, b]: string[], now: string) {
  return a <= b ? now >= a && now <= b : now >= a || now <= b
}
export function validate(x: Schedule) {
  const periods: string[][] = []
  for (const p of x.plans) {
    if (!p.name.trim()) return '请填写方案名称'
    for (const pair of p.period) {
      if (!pair[0] || !pair[1]) return '请补全时段'
      if (periods.some((other) => contains(other, pair[0]) || contains(pair, other[0])))
        return '排班时段重叠，请调整起止分钟'
      periods.push(pair)
    }
    for (const [key, rooms] of Object.entries(p.rooms)) {
      for (const r of rooms) {
        if (r.skip) continue
        if (r.operators.length > facilities[key][3]) return p.name + ' · ' + facilities[key][0] + ' 人数超限'
        if (key !== 'processing' && !r.operators.length && !r.autofill)
          return p.name + ' · ' + facilities[key][0] + ' 请填写干员、自动填充或跳过'
      }
    }
    if (!Object.values(p.rooms).some((list) => list.some((r) => !r.skip)))
      return p.name + ' 至少需要一个启用的房间'
  }
  return ''
}
interface Oper {
  name: string
  skill?: number
}
export interface Work {
  stage_name: string
  doc?: { title?: string; details?: string }
  opers?: Oper[]
  groups?: { name: string; opers: Oper[] }[]
  actions: { type?: string; name?: string; location?: number[]; kills?: number; direction?: string }[]
}
export function parseWork(x: unknown): Work {
  const validOp = (o: unknown) => object(o) && typeof o.name === 'string'
  if (
    !object(x) ||
    typeof x.stage_name !== 'string' ||
    !x.stage_name.trim() ||
    !Array.isArray(x.actions) ||
    !x.actions.length ||
    x.actions.some(
      (a) =>
        !object(a) || (a.location !== undefined && (!Array.isArray(a.location) || a.location.length !== 2)),
    ) ||
    (x.opers !== undefined && (!Array.isArray(x.opers) || !x.opers.every(validOp))) ||
    (x.groups !== undefined &&
      (!Array.isArray(x.groups) ||
        x.groups.some((g) => !validOp(g) || !Array.isArray(g.opers) || !g.opers.every(validOp)))) ||
    (x.type && x.type !== 'Copilot')
  )
    throw Error('需要普通作业 JSON，请检查关卡、编队和行动列表')
  return x as unknown as Work
}
