import { BroadcastChannel as NativeChannel } from 'node:worker_threads'
import { renderHook } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { publishTabSync, useTabSync, type TabSyncMessage } from './tabsync'

function nextDelivery<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(delivered => { resolve = delivered })
  return { promise, resolve }
}

it('exchanges real channel messages and dispatches only to currently mounted consumers', async () => {
  const channels: NativeChannel[] = []
  vi.stubGlobal('BroadcastChannel', class extends NativeChannel {
    constructor(name: string) { super(name); channels.push(this) }
  })
  const peer = new NativeChannel('simo.tab-sync.v1')
  const firstReceived = vi.fn()
  const secondReceived = vi.fn()
  const active: TabSyncMessage = { type: 'active_session_changed', sessionId: 'child', opId: 'peer:1', tabId: 'peer', at: 1 }
  const cursor: TabSyncMessage = { type: 'read_cursor_changed', sessionId: 'child', opId: 'peer:2', at: 2 }
  try {
    const firstEvent = nextDelivery<void>()
    const listener = renderHook(({ handler }) => useTabSync(handler), {
      initialProps: {handler: (message: TabSyncMessage) => {firstReceived(message); firstEvent.resolve()}},
    })
    peer.postMessage(active)
    await firstEvent.promise
    expect(firstReceived.mock.calls).toEqual([[active]])

    const nextEvent = nextDelivery<void>()
    listener.rerender({ handler: (message: TabSyncMessage) => {secondReceived(message); nextEvent.resolve()} })
    peer.postMessage(cursor)
    await nextEvent.promise
    expect(firstReceived).toHaveBeenCalledTimes(1)
    expect(secondReceived.mock.calls).toEqual([[cursor]])

    listener.unmount()
    const outbound = nextDelivery<unknown>()
    peer.onmessage = event => outbound.resolve(event.data)
    publishTabSync(cursor)
    await expect(outbound.promise).resolves.toEqual(cursor)

    // A second mounted consumer provides a delivery barrier after the first unmounts.
    const afterUnmount = nextDelivery<TabSyncMessage>()
    const last = renderHook(() => useTabSync(afterUnmount.resolve))
    peer.postMessage(active)
    await expect(afterUnmount.promise).resolves.toEqual(active)
    expect(secondReceived).toHaveBeenCalledTimes(1)
    last.unmount()
  } finally {
    peer.close()
    for (const channel of channels) channel.close()
    vi.unstubAllGlobals()
  }
})
