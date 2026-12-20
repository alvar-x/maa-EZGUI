// A burst during a read needs just one more snapshot after that read settles.
export function coalesceRefresh(...reads: Array<() => Promise<unknown>>) {
  let pending: Promise<void> | undefined
  let queued = false

  async function drain() {
    try {
      do {
        queued = false
        await Promise.allSettled(reads.map((read) => Promise.resolve().then(read)))
      } while (queued)
    } finally {
      pending = undefined
    }
  }

  return () => {
    if (pending) queued = true
    else pending = drain()
    return pending
  }
}
