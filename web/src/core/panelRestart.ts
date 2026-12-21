// The old process can still answer /health/ready until systemd stops it.
// Keep the target even if a fresh SSE snapshot arrives before the next poll.
export function followPanelRestart(
  target: string,
  readiness: (signal: AbortSignal) => Promise<{ status: string; version: string }>,
  reload: () => void,
  timeout: () => void,
) {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout>
  const deadline = setTimeout(() => {
    stop()
    timeout()
  }, 45_000)

  function stop() {
    clearTimeout(deadline)
    clearTimeout(timer)
    controller.abort()
  }

  async function poll() {
    let ready
    try {
      ready = await readiness(controller.signal)
    } catch {
      // A short connection failure is expected during restart.
    }
    if (controller.signal.aborted) return
    if (ready?.status === 'ready' && ready.version === target) {
      stop()
      reload()
      return
    }
    timer = setTimeout(poll, 1500)
  }
  timer = setTimeout(poll, 1500)
  return stop
}
