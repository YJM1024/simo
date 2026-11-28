import type { ViewBlock } from './view-model'

interface Change {
  sessionId: string
  type: string
  pageId?: string
}
const updates = new EventTarget()

/** Use the existing session socket; opening the workbench does not create a second subscription. */
export function publishViewChange(sessionId: string, type: string, pageId?: string) {
  if (
    [
      'view.updated',
      'workflow.updated',
      'task.updated',
      'task.progress',
      'message.created',
      'reconnected',
    ].includes(type)
  )
    updates.dispatchEvent(new CustomEvent<Change>('change', { detail: { sessionId, type, pageId } }))
}

function listen(sessionId: string, handler: (change: Change) => void) {
  const listener = (event: Event) => {
    const change = (event as CustomEvent<Change>).detail
    if (change.sessionId === sessionId) handler(change)
  }
  updates.addEventListener('change', listener)
  return () => updates.removeEventListener('change', listener)
}

export function watchViewList(sessionId: string, refresh: () => void) {
  return listen(sessionId, (change) => {
    if (change.type === 'view.updated' || change.type === 'reconnected') refresh()
  })
}

export function watchViewBindings(
  sessionId: string,
  pageId: string,
  blocks: ViewBlock[],
  refresh: () => void
) {
  let timer: number | undefined
  const started = Date.now()
  const off = listen(sessionId, (change) => {
    if (change.type === 'view.updated' || change.type === 'reconnected') {
      if (!change.pageId || change.pageId === pageId) {
        window.clearTimeout(timer)
        timer = undefined
        refresh()
      }
      return
    }
    const name = 'ws:' + (change.type === 'task.progress' ? 'task.updated' : change.type)
    const bindings = blocks.map((b) => b.data?.refresh).filter((rule) => rule?.on.includes(name))
    if (!bindings.length || timer !== undefined) return
    const delay = Math.max(...bindings.map((rule) => Math.max(1, rule?.maxEverySec || 5))) * 1000
    timer = window.setTimeout(
      () => {
        timer = undefined
        refresh()
      },
      Math.max(0, started + delay - Date.now())
    )
  })
  return () => {
    off()
    window.clearTimeout(timer)
  }
}
