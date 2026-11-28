import { afterEach, describe, expect, it, vi } from 'vitest'
import { publishTabSync, winsTabSyncTiebreak } from './tabsync'

afterEach(() => vi.unstubAllGlobals())

describe('active session and unread cursor ordering', () => {
  it('converges on the same winner regardless of arrival order, and ignores replays', () => {
    const newer = { at: 101, tabId: 'a' }
    const earlier = { at: 100, tabId: 'z' }
    expect(winsTabSyncTiebreak(newer, earlier)).toBe(true)
    expect(winsTabSyncTiebreak(earlier, newer)).toBe(false)
    expect(winsTabSyncTiebreak(newer, { ...newer })).toBe(false)
    const simultaneous = { at: newer.at, tabId: 'b' }
    expect(winsTabSyncTiebreak(simultaneous, newer)).toBe(true)
    expect(winsTabSyncTiebreak(newer, simultaneous)).toBe(false)
  })

  it('keeps the user action available when a browser lacks or blocks the channel', () => {
    const message = { type: 'active_session_changed', tabId: 'tab-a', opId: 'first', at: 1, sessionId: 'child' } as const
    vi.stubGlobal('BroadcastChannel', undefined)
    expect(() => publishTabSync(message)).not.toThrow()
    vi.stubGlobal('BroadcastChannel', class { constructor() { throw new DOMException('blocked', 'SecurityError') } })
    expect(() => publishTabSync(message)).not.toThrow()
  })
})
