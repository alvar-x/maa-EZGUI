import test from 'node:test'
import assert from 'node:assert/strict'
import { contains, normalize, validate, parseWork } from '../src/extensions/files.ts'
import { readFileSync } from 'node:fs'
import {
  buildExtensionVisualPayload, combinations, depotPulls, filterAndSortOperators, findSavedTask, recentRecognitions, recruitFloor, unownedPredicate,
} from '../src/extensions/model.ts'

test('跨夜、闭区间、重叠时段与附加字段', () => {
  const x = normalize({
    plans: [
      {
        name: '夜班',
        period: [['22:00', '5:59']],
        rooms: { power: [{ operators: ['甲'] }] },
        drones: { enable: false },
      },
    ],
  })
  const p = x.plans[0]
  assert.equal(validate(x), '')
  assert.equal(p.drones.enable, false)
  assert.ok(contains(p.period[0], '05:59'))
  assert.ok(!contains(p.period[0], '06:00'))
  p.period.push(['05:59', '09:00'])
  assert.match(validate(x), /重叠/)
  assert.throws(() => normalize({ plans: [{ rooms: {}, period: [['25:00', '06:30']] }] }))
  assert.throws(() => normalize({ plans: [{ rooms: { power: [{ operators: '甲' }] } }] }))
})
test('普通作业校验', () => {
  const x = { stage_name: '1-7', opers: [{ name: '甲' }], actions: [{ name: '甲', location: [1, 2] }] }
  assert.equal(parseWork(x), x)
  assert.throws(() => parseWork({ ...x, actions: [] }))
  assert.throws(() => parseWork({ ...x, groups: [{}] }))
})
test('公招时长、六星前提和组合上限', () => {
  const pool = [
    { name: '甲', rarity: 6, tags: ['治疗', '高级资深干员'] },
    { name: '乙', rarity: 4, tags: ['治疗', '近战位', '支援', '防护'] },
    { name: '丙', rarity: 1, tags: ['治疗'] },
  ]
  assert.deepEqual(combinations(pool, ['治疗'], false)[0].matches, [pool[1]])
  assert.equal(combinations(pool, ['治疗'], true)[0].floor, 1)
  assert.equal(combinations(pool, ['治疗', '高级资深干员'], false)[0].floor, 6)
  assert.equal(combinations(pool, ['治疗', '近战位', '支援', '防护'], false).length, 14)
})

function schema(id) {
  return JSON.parse(readFileSync(new URL(`../../schemas/tasks/${id}.json`, import.meta.url), 'utf8'))
}

const startup = schema('StartUp')
const options = { schemas: [startup], tasks: [] }

test('扩展默认先启动游戏，使用当前定义版本并在结束后释放设备', () => {
  for (const kind of ['Depot', 'OperBox', 'Recruit', 'Infrast', 'Copilot', 'SSSCopilot', 'ParadoxCopilot', 'Custom', 'Reclamation']) {
    const def = schema(kind)
    const visual = buildExtensionVisualPayload(def, {}, options)
    assert.equal(visual.schemaVersion, 2)
    assert.equal(visual.postAction, 'release')
    assert.deepEqual(visual.steps.map((s) => s.definitionId), ['StartUp', kind])
    const [start, tool] = visual.steps
    assert.notEqual(start.id, tool.id)
    assert.ok(start.enabled && tool.enabled)
    assert.equal(start.definitionVersion, startup.version)
    assert.equal(tool.definitionVersion, def.version)
    assert.equal(start.params.client_type, 'Bilibili')
    assert.equal(start.params.start_game_enabled, true)
  }
})

test('只继承最近有效的启动步骤客户端，保留扩展参数和其余默认值', () => {
  function saved(client_type, enabled = true) {
    const params = { client_type, start_game_enabled: false, account_name: '不应继承' }
    return { visual: { steps: [{ definitionId: 'StartUp', enabled, params }] } }
  }
  const tasks = [
    { ...saved('Bilibili'), archived: true },
    { ...saved('Bilibili'), ephemeral: true },
    saved('Bilibili', false),
    saved('Official'),
    saved('YoStarEN'),
  ]
  const params = { filename: 'work.json', loop_times: 3 }
  const visual = buildExtensionVisualPayload(schema('Copilot'), params, { ...options, tasks })
  const [start, tool] = visual.steps
  assert.equal(start.params.client_type, 'Official')
  assert.equal(start.params.start_game_enabled, true)
  assert.equal(start.params.account_name, '')
  assert.equal(tool.params.filename, 'work.json')
  assert.equal(tool.params.loop_times, 3)
  assert.equal(tool.params.formation, schema('Copilot').fields.find((f) => f.key === 'formation').default)
})

test('取消自动启动只运行扩展步骤，直接运行 StartUp 不重复添加', () => {
  const visual = buildExtensionVisualPayload(schema('Depot'), {}, { ...options, autoStart: false })
  assert.deepEqual(visual.steps.map((s) => s.definitionId), ['Depot'])
  assert.equal(visual.postAction, 'release')
  const single = buildExtensionVisualPayload(startup, { client_type: 'YoStarJP' }, options)
  assert.deepEqual(single.steps.map((s) => s.definitionId), ['StartUp'])
  assert.equal(single.steps[0].params.client_type, 'YoStarJP')
})

test('扩展只取消保存同名、未归档、非临时的单次任务', () => {
  const name = '干员练度识别'
  const tasks = [{ name, archived: true }, { name, ephemeral: true }, { name: name + '副本' }]
  assert.equal(findSavedTask(tasks, name), undefined)
  const saved = { name, id: 'saved' }
  assert.equal(findSavedTask([...tasks, saved], name), saved)
})

test('按任务名或步骤找到最近十次成功公招和最新成功练度', () => {
  const runs = Array.from({ length: 12 }, (_, createdAt) => ({
    createdAt, taskName: '公招标签识别', status: 'succeeded',
  }))
  runs.push(
    { createdAt: 12, steps: [{ taskType: 'Recruit' }], status: 'succeeded' },
    { createdAt: 13, taskName: '公招标签识别', status: 'failed' },
    { createdAt: 14, taskName: '干员练度识别', status: 'succeeded' },
    { createdAt: 15, steps: [{ taskType: 'OperBox' }], status: 'succeeded' },
    { createdAt: 16, taskName: '干员练度识别', status: 'running' },
  )
  assert.deepEqual(recentRecognitions(runs, 'Recruit').map((r) => r.createdAt), [12, 11, 10, 9, 8, 7, 6, 5, 4, 3])
  assert.deepEqual(recentRecognitions(runs, 'OperBox'), [runs[15]])
})

test('历史按九小时最高保底分类，机器人、未知标签归入三星', () => {
  const pool = [
    { rarity: 6, tags: ['高级资深干员'] },
    { rarity: 5, tags: ['治疗', '远程位'] },
    { rarity: 4, tags: ['治疗'] },
    { rarity: 3, tags: ['远程位'] },
    { rarity: 1, tags: ['支援机械', '治疗'] },
  ]
  assert.equal(recruitFloor(pool, ['高级资深干员', '治疗']), 6)
  assert.equal(recruitFloor(pool, ['治疗', '远程位']), 5)
  assert.equal(recruitFloor(pool, ['治疗']), 4)
  for (const tag of ['远程位', '支援机械', '未知']) assert.equal(recruitFloor(pool, [tag]), 3)
})

test('持有数据按 ID 或名字匹配，没有有效数据时不标新', () => {
  const op = { id: 'a', name: '甲' }
  for (const roster of [undefined, [], [{ id: '', name: '' }]]) {
    assert.equal(unownedPredicate(roster)(op), false)
  }
  const missing = unownedPredicate([{ id: 'a' }, { name: '乙' }])
  const other = { id: 'c', name: '丙' }
  assert.deepEqual([op, { id: 'b', name: '乙' }, other].filter(missing), [other])
})

test('仓库抽数只计算十连和单抽凭证，缺少的凭证按零张计算', () => {
  assert.deepEqual(depotPulls({ 7004: 3, 7003: 7, 4003: 18000, 4002: 60 }), {
    tenPulls: 3, singlePulls: 7, pulls: 37,
  })
  assert.equal(depotPulls({ 7004: 2 }).pulls, 20)
  assert.equal(depotPulls({ 7003: 8 }).pulls, 8)
  assert.equal(depotPulls({}).pulls, 0)
  assert.equal(depotPulls().pulls, 0)
})

test('干员等级和稀有度排序逐级比较精英化、等级、星级、潜能和资源序号', () => {
  const base = { elite: 1, level: 50, rarity: 5, potential: 1 }
  const roster = [
    { ...base, id: 'a', rarity: 6, elite: 0, level: 80 },
    { ...base, id: 'b', level: 51, rarity: 4 },
    { ...base, id: 'c', potential: 2 },
    { ...base, id: 'd' },
    { ...base, id: 'e' },
    { ...base, id: 'f', rarity: 6 },
  ]
  const catalog = { sortIndex: { d: 10, e: 2 } }
  const order = (key, dir) =>
    filterAndSortOperators(roster, catalog, '', 'ALL', key, dir).map(o => o.id).join('')
  assert.equal(order(), 'bfcdea')
  assert.equal(order('level', 'asc'), 'aedcfb')
  assert.equal(order('rarity'), 'facdeb')
  assert.equal(order('rarity', 'asc'), 'bedcaf')
  assert.equal(order('obtained'), 'abcdef')
  assert.equal(order('obtained', 'asc'), 'fedcba')
  assert.equal(order('obtained'), 'abcdef')
})

test('职业和名称或 ID 组合筛选保留识别顺序，资源缺失时仍可查看全部干员', () => {
  const roster = [
    { name: '甲', id: 'char_3' },
    { name: '乙', id: 'char_1' },
    { name: '甲乙', id: 'char_2' },
  ]
  const catalog = { professions: { char_3: 'CASTER', char_1: 'MEDIC', char_2: 'CASTER' } }
  const filter = (query, profession, dir) =>
    filterAndSortOperators(roster, catalog, query, profession, 'obtained', dir).map(o => o.name)
  assert.deepEqual(filter('乙', 'CASTER'), ['甲乙'])
  assert.deepEqual(filter(' CHAR_1 ', 'ALL'), ['乙'])
  assert.deepEqual(filter('', 'CASTER'), ['甲', '甲乙'])
  assert.deepEqual(filter('', 'CASTER', 'asc'), ['甲乙', '甲'])
  assert.deepEqual(filter('', 'TANK'), [])
  assert.deepEqual(filterAndSortOperators(roster, {}).map(o => o.id), ['char_3', 'char_2', 'char_1'])
})
