import { ref, watch, type Ref } from 'vue'

type StreamState = 'connecting' | 'streaming' | 'retrying' | 'stalled'
const maxRetries = 3

function hasFrame(iframe: HTMLIFrameElement | null): boolean {
  try {
    const doc = iframe?.contentDocument
    if (!doc) return false
    const video = doc.querySelector('video')
    if (video) return video.videoWidth > 0 && video.readyState >= 2

    // ws-scrcpy also creates a transparent touch-layer. Only sample the
    // video layer, without acquiring or changing the player's own context.
    const canvas = doc.querySelector<HTMLCanvasElement>('canvas.video-layer')
    if (!canvas?.width || !canvas.height) return false
    const sample = doc.createElement('canvas')
    sample.width = sample.height = 1
    const ctx = sample.getContext('2d')
    if (!ctx) return false
    ctx.drawImage(canvas, 0, 0, 1, 1)
    return ctx.getImageData(0, 0, 1, 1).data[3] > 0
  } catch {
    // The frame may be navigating or inaccessible during an upstream error.
    return false
  }
}

export function useScreenStream(leaseId: Ref<string | undefined>, visible: Ref<boolean>) {
  const iframeEl = ref<HTMLIFrameElement | null>(null)
  const iframeKey = ref(0)
  const streamState = ref<StreamState>('connecting')
  const retryCount = ref(0)

  function reconnectStream() {
    if (!leaseId.value) return
    retryCount.value = 0
    streamState.value = 'connecting'
    iframeKey.value++
  }

  // Heartbeats replace the lease object without changing its ID.
  watch(leaseId, reconnectStream)
  watch([leaseId, visible, iframeKey], ([id, shown], _, onCleanup) => {
    if (!id || !shown || streamState.value === 'streaming' || streamState.value === 'stalled') return

    // Start the deadline even when the iframe never fires load.
    const deadline = Date.now() + 3500 + 1000 * retryCount.value
    let timer = setTimeout(poll, 400)
    onCleanup(() => clearTimeout(timer))

    function poll() {
      if (hasFrame(iframeEl.value)) {
        streamState.value = 'streaming'
        return
      }
      const remaining = deadline - Date.now()
      if (remaining > 0) {
        timer = setTimeout(poll, Math.min(400, remaining))
      } else if (retryCount.value < maxRetries) {
        retryCount.value++
        streamState.value = 'retrying'
        iframeKey.value++
      } else {
        streamState.value = 'stalled'
      }
    }
  }, { immediate: true })

  return { iframeEl, iframeKey, streamState, retryCount, reconnectStream }
}
