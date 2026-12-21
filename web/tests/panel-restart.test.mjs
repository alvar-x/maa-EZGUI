import test from 'node:test'
import assert from 'node:assert/strict'
import { followPanelRestart } from '../src/core/panelRestart.ts'

test('restart waits through old process, disconnection and degraded startup', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const responses = [
    { status: 'ready', version: 'old' },
    null,
    { status: 'degraded', version: 'new' },
    { status: 'ready', version: 'new' },
  ]
  const reload = t.mock.fn()
  const timeout = t.mock.fn()
  followPanelRestart('new', async () => {
    const next = responses.shift()
    if (!next) throw new Error('disconnected')
    return next
  }, reload, timeout)
  for (let i = 0; i < 4; i++) {
    assert.equal(reload.mock.callCount(), 0)
    t.mock.timers.tick(1500)
    await Promise.resolve()
  }
  t.mock.timers.tick(45_000)
  assert.equal(reload.mock.callCount(), 1)
  assert.equal(timeout.mock.callCount(), 0)
})

test('timeout and cancellation both stop outstanding readiness probes', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  for (const cancel of [true, false]) {
    const pending = Promise.withResolvers()
    const reload = t.mock.fn()
    const timeout = t.mock.fn()
    let signal
    const stop = followPanelRestart('new', (s) => {
      signal = s
      return pending.promise
    }, reload, timeout)
    t.mock.timers.tick(1500)
    if (cancel) stop()
    t.mock.timers.tick(45_000)
    assert.equal(signal.aborted, true)
    pending.resolve({ status: 'ready', version: 'new' })
    await Promise.resolve()
    assert.equal(timeout.mock.callCount(), cancel ? 0 : 1)
    assert.equal(reload.mock.callCount(), 0)
  }
})
