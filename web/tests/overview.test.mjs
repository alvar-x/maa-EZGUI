import test from 'node:test'
import assert from 'node:assert/strict'
import { overviewPostAction } from '../src/core/overview.ts'

test('Overview defaults one-off tasks to release and preserves explicit post actions', () => {
  assert.equal(overviewPostAction(), 'release')
  for (const saved of ['release', 'keep_alive', 'close_game']) {
    assert.equal(overviewPostAction(saved), saved)
  }
})
