import type { PostAction } from './types'

export function overviewPostAction(saved?: PostAction): PostAction {
  return saved || 'release'
}
