import test from 'node:test'
import assert from 'node:assert/strict'
import { createServer } from 'vite'

async function fixture(t) {
  const server = await createServer({
    root: new URL('../', import.meta.url).pathname,
    server: { middlewareMode: true, hmr: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  })
  const state = await server.ssrLoadModule('/src/core/state.ts')
  const { api, ApiError } = await server.ssrLoadModule('/src/api/client.ts')
  const events = new EventTarget()
  events.close = t.mock.fn()
  const original = globalThis.EventSource
  globalThis.EventSource = class { constructor() { return events } }
  state.appState.auth.authenticated = true
  state.startSSE()
  t.after(async () => {
    state.stopSSE()
    state.stopLeaseHeartbeat()
    globalThis.EventSource = original
    await server.close()
  })
  const timer = t.mock.method(globalThis, 'setInterval', () => 42)
  const clear = t.mock.method(globalThis, 'clearInterval')
  const tick = () => timer.mock.calls.at(-1).arguments[0]()
  const emit = type => events.dispatchEvent(new MessageEvent(type, { data: JSON.stringify({ type }) }))
  return { ...state, api, ApiError, tick, clear, events, emit }
}

test('unreachable auth status waits for a successful retry before showing setup or login', async t => {
  const { api, appState, refreshAuth } = await fixture(t)
  appState.auth.authenticated = false
  api.authStatus = async () => { throw new TypeError('offline') }
  await refreshAuth()
  assert.equal(appState.authLoading, false)
  assert.equal(appState.authStatusError, true)
  assert.equal(appState.auth.initialized, false)
  api.authStatus = async () => ({ initialized: true, authenticated: false, authDisabled: false })
  await refreshAuth()
  assert.equal(appState.authStatusError, false)
  assert.equal(appState.auth.initialized, true)
})

const lease = { leaseId: 'first', gameStarted: false, expiresAt: 100 }

test('late heartbeat success and failure cannot revive a released lease or stop a replacement', async t => {
  const { api, ApiError, appState, startLeaseHeartbeat, releaseActiveLease, tick } = await fixture(t)
  api.overview = async () => ({})
  api.releaseLease = async () => ({ ok: true })
  const late = Promise.withResolvers()
  api.heartbeatLease = () => late.promise
  startLeaseHeartbeat(lease)
  const pending = tick()
  await releaseActiveLease()
  late.resolve(lease)
  await pending
  assert.equal(appState.activeLease, null)

  const failed = Promise.withResolvers()
  api.heartbeatLease = () => failed.promise
  startLeaseHeartbeat(lease)
  const stale = tick()
  startLeaseHeartbeat({ ...lease, expiresAt: 200 })
  failed.reject(new ApiError(404, 'old lease'))
  await stale
  assert.equal(appState.activeLease.expiresAt, 200)
})

test('heartbeat retries a transient failure, keeps a local game launch and stops on 404', async t => {
  const { api, ApiError, appState, startLeaseHeartbeat, tick, clear } = await fixture(t)
  api.overview = async () => ({})
  startLeaseHeartbeat(lease)
  api.heartbeatLease = async () => { throw new TypeError('offline') }
  await tick()
  assert.equal(appState.activeLease.leaseId, lease.leaseId)
  assert.equal(clear.mock.callCount(), 0)
  const renewed = Promise.withResolvers()
  api.heartbeatLease = () => renewed.promise
  const pending = tick()
  appState.activeLease = { ...lease, gameStarted: true }
  renewed.resolve({ ...lease, expiresAt: 300 })
  await pending
  assert.equal(appState.activeLease.expiresAt, 300)
  assert.equal(appState.activeLease.gameStarted, true)
  api.heartbeatLease = async () => { throw new ApiError(404, 'gone') }
  await tick()
  assert.equal(appState.activeLease, null)
  assert.equal(clear.mock.callCount(), 1)
})

test('only consecutive transient failures count toward the retry limit', async t => {
  const { api, appState, startLeaseHeartbeat, tick } = await fixture(t)
  api.overview = async () => ({})
  startLeaseHeartbeat(lease)
  const offline = async () => { throw new TypeError('offline') }
  api.heartbeatLease = offline
  await tick()
  await tick()
  api.heartbeatLease = async () => lease
  await tick()
  api.heartbeatLease = offline
  await tick()
  await tick()
  assert.equal(appState.activeLease.leaseId, lease.leaseId)
  await tick()
  assert.equal(appState.activeLease, null)
})

test('out-of-order SSE snapshots cannot regress overview, catalog or sequence', async t => {
  const { api, appState, emit } = await fixture(t)
  const slow = Promise.withResolvers()
  const snapshots = {
    overview: n => ({ serverTime: n }),
    listTasks: n => ({ tasks: [{ id: n }] }),
    listPlans: n => ({ plans: [{ plan: { id: n } }] }),
    getSequence: n => ({ sequence: { revision: n } }),
  }
  for (const [name, snapshot] of Object.entries(snapshots)) {
    let count = 0
    api[name] = async () => {
      const n = ++count
      if (n === 1) await slow.promise
      return snapshot(n)
    }
  }
  emit('sequence.changed')
  emit('sequence.changed')
  emit('run.step_updated')
  const flush = () => new Promise(resolve => setImmediate(resolve))
  await flush()
  assert.equal(appState.sequencePreview.sequence.revision, 2)
  slow.resolve()
  await flush()
  assert.equal(appState.overview.serverTime, 3)
  assert.equal(appState.tasks[0].id, 2)
  assert.equal(appState.plans[0].plan.id, 2)
  assert.equal(appState.sequencePreview.sequence.revision, 2)
})

test('only protected 401s end the session, close SSE and cancel heartbeat', async t => {
  const { api, appState, startLeaseHeartbeat, clear, events } = await fixture(t)
  startLeaseHeartbeat(lease)
  t.mock.method(globalThis, 'fetch', async () => new Response('', { status: 401 }))
  for (const request of [api.authStatus, api.authLogin, api.authSetup]) {
    await assert.rejects(request('invalid'), { status: 401 })
    assert.equal(appState.auth.authenticated, true)
    assert.equal(appState.sseConnected, true)
  }
  await assert.rejects(api.overview(), { status: 401 })
  assert.equal(appState.auth.authenticated, false)
  assert.equal(appState.sseConnected, false)
  assert.equal(events.close.mock.callCount(), 1)
  assert.equal(appState.activeLease, null)
  assert.equal(clear.mock.callCount(), 1)
})

test('explicit logout releases the screen before invalidating all sessions', async t => {
  const { api, appState, startLeaseHeartbeat, logout } = await fixture(t)
  startLeaseHeartbeat(lease)
  const calls = []
  api.releaseLease = async id => calls.push(id)
  api.authLogoutAll = async () => calls.push('logout')
  await logout(true)
  assert.deepEqual(calls, ['first', 'logout'])
  assert.equal(appState.auth.authenticated, false)
  assert.equal(appState.activeLease, null)
  assert.equal(appState.sseConnected, false)
})
