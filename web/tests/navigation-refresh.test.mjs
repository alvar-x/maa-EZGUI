import test from 'node:test'
import assert from 'node:assert/strict'
import { coalesceRefresh } from '../src/core/refresh.ts'

test('rapid navigation shares the pending refresh and queues one fresh snapshot', async () => {
  const first = Promise.withResolvers()
  const started = []
  let active = 0
  let peak = 0
  let destination = 'overview'
  const refresh = coalesceRefresh(async () => {
    started.push(destination)
    peak = Math.max(peak, ++active)
    await first.promise
    active--
  })

  const pending = refresh()
  await Promise.resolve()
  for (destination of ['tasks', 'settings', 'screen', 'screen']) {
    assert.equal(refresh(), pending)
  }
  assert.deepEqual(started, ['overview'])
  first.resolve()
  await pending
  assert.deepEqual(started, ['overview', 'screen'])
  assert.equal(peak, 1)
  await refresh()
  assert.equal(started.length, 3)
})

test('failed reads do not block parallel reads or let a queued refresh start early', async () => {
  const slow = Promise.withResolvers()
  let calls = 0
  const refresh = coalesceRefresh(
    () => { throw new Error('unavailable') },
    async () => { throw new Error('request failed') },
    async () => { calls++ },
    () => slow.promise,
  )
  const pending = refresh()
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(calls, 1)
  assert.equal(refresh(), pending)
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(calls, 1)
  slow.resolve()
  await pending
  assert.equal(calls, 2)
})

test('authenticated navigation updates all panel data and replaces only a dropped SSE connection', async (t) => {
  const { createServer } = await import('vite')
  const server = await createServer({
    root: new URL('../', import.meta.url).pathname,
    server: { middlewareMode: true, hmr: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  })
  t.after(() => server.close())
  const { appState, refreshOnNavigate, bootstrapData, stopSSE } = await server.ssrLoadModule('/src/core/state.ts')
  const { api } = await server.ssrLoadModule('/src/api/client.ts')
  const connections = []
  globalThis.EventSource = class {
    constructor() { connections.push(this) }
    addEventListener() {}
    close() { this.closed = true }
  }
  t.after(() => {
    stopSSE()
    delete globalThis.EventSource
  })

  const reads = {
    overview: { serverTime: 1 },
    taskSchemas: { steps: [{ id: 'step' }] },
    listTasks: { tasks: [{ id: 'task' }] },
    listPlans: { plans: [{ plan: { id: 'plan' } }] },
    getSequence: { sequence: { revision: 2 } },
    listIncidents: { incidents: [{ id: 'incident' }] },
    getSettings: { version: 'new' },
    getUpdateStatus: { history: [{ id: 'update' }] },
  }
  for (const [name, result] of Object.entries(reads)) api[name] = t.mock.fn(async () => result)
  api.getPRTSEvents = async () => ({})
  await refreshOnNavigate()
  assert.equal(appState.navigationRefreshTick, 0)
  assert.equal(connections.length, 0)

  appState.auth.authenticated = true
  await bootstrapData()
  await refreshOnNavigate()
  assert.equal(appState.navigationRefreshTick, 2)
  assert.equal(connections.length, 1)
  for (const name of Object.keys(reads)) assert.equal(api[name].mock.callCount(), 2, name)
  assert.equal(appState.overview.serverTime, 1)
  assert.equal(appState.schemas[0].id, 'step')
  assert.equal(appState.tasks[0].id, 'task')
  assert.equal(appState.plans[0].plan.id, 'plan')
  assert.equal(appState.sequencePreview.sequence.revision, 2)
  assert.equal(appState.incidents[0].id, 'incident')
  assert.equal(appState.settings.version, 'new')
  assert.equal(appState.updateStatus.history[0].id, 'update')

  connections[0].onerror()
  api.getSettings = async () => { throw new Error('unavailable') }
  api.listIncidents = async () => ({ incidents: [] })
  await refreshOnNavigate()
  assert.equal(connections.length, 2)
  assert.equal(connections[0].closed, true)
  assert.equal(appState.settings.version, 'new')
  assert.equal(appState.incidents.length, 0)
})
