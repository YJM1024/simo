import type { Message } from './types'

/** The store assigns one insertion sequence across all sessions. Older servers omit it. */
export function compareMessages(a: Message, b: Message): number {
  if (a.at !== b.at) return a.at - b.at
  if (a.sequence === b.sequence) return 0
  if (a.sequence === undefined) return 1
  if (b.sequence === undefined) return -1
  return a.sequence - b.sequence
}

/** Replace a fetched page as an ordered block, including on servers without sequence. */
export function mergeMessagePage(previous: Message[], incoming: Message[]): Message[] {
  const page = new Map(incoming.map((message) => [message.id, message]))
  const retained = previous.filter((message) => !page.has(message.id))
  return [...retained, ...page.values()].sort(compareMessages)
}
