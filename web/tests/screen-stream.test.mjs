import test from 'node:test'
import assert from 'node:assert/strict'
import { effectScope, nextTick, ref } from 'vue'
import { useScreenStream } from '../src/core/screenStream.ts'

function setup(t) {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'] })
  const scope = effectScope()
  t.after(() => scope.stop())
  const lease = ref('lease')
  const visible = ref(true)
  const stream = scope.run(() => useScreenStream(lease, visible))
  const tick = async (ms) => {
    t.mock.timers.tick(ms)
    await nextTick()
  }
  return { ...stream, lease, visible, scope, tick }
}

test('a silent iframe retries three times, stalls and can reconnect on the same lease', async (t) => {
  const { iframeKey, streamState, retryCount, reconnectStream, lease, tick } = setup(t)
  for (const [index, delay] of [3500, 4500, 5500].entries()) {
    await tick(delay - 1)
    assert.equal(iframeKey.value, index)
    await tick(1)
    assert.equal(iframeKey.value, index + 1)
    assert.equal(streamState.value, 'retrying')
  }
  await tick(6500)
  assert.equal(streamState.value, 'stalled')
  await tick(60000)
  assert.equal(iframeKey.value, 3)
  reconnectStream()
  await nextTick()
  assert.equal(streamState.value, 'connecting')
  assert.equal(retryCount.value, 0)
  assert.equal(iframeKey.value, 4)
  assert.equal(lease.value, 'lease')
  await tick(3500)
  assert.equal(retryCount.value, 1)
})

test('the first decoded frame stops polling and navigation preserves the healthy iframe', async (t) => {
  const { iframeEl, iframeKey, streamState, visible, tick } = setup(t)
  const video = { videoWidth: 1280, readyState: 1 }
  const querySelector = t.mock.fn(() => video)
  iframeEl.value = { contentDocument: { querySelector } }
  await tick(400)
  assert.equal(streamState.value, 'connecting')
  video.readyState = 2
  await tick(400)
  assert.equal(streamState.value, 'streaming')
  visible.value = false
  await nextTick()
  visible.value = true
  await nextTick()
  await tick(30000)
  assert.equal(querySelector.mock.callCount(), 2)
  assert.equal(iframeKey.value, 0)
})

test('hidden, inactive and unmounted screens do not poll or reload', async (t) => {
  const { iframeEl, iframeKey, visible, lease, scope, tick } = setup(t)
  const querySelector = t.mock.fn(() => null)
  iframeEl.value = { contentDocument: { querySelector } }
  visible.value = false
  await nextTick()
  await tick(30000)
  assert.equal(iframeKey.value, 0)
  visible.value = true
  await nextTick()
  await tick(3500)
  assert.equal(iframeKey.value, 1)
  lease.value = undefined
  await nextTick()
  await tick(30000)
  assert.equal(iframeKey.value, 1)
  lease.value = 'another'
  await nextTick()
  scope.stop()
  await tick(30000)
  assert.equal(querySelector.mock.callCount(), 2)
})

test('a transparent canvas is not a video frame', async (t) => {
  const { iframeEl, streamState, tick } = setup(t)
  let alpha = 0
  const ctx = { drawImage() {}, getImageData: () => ({ data: [0, 0, 0, alpha] }) }
  iframeEl.value = { contentDocument: {
    querySelector: (selector) => selector === 'canvas.video-layer' ? { width: 1280, height: 720 } : null,
    createElement: () => ({ getContext: () => ctx }),
  } }
  await tick(400)
  assert.equal(streamState.value, 'connecting')
  alpha = 255
  await tick(400)
  assert.equal(streamState.value, 'streaming')
})
