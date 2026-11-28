import { expect, it } from 'vitest'
import { compareMessages, mergeMessagePage } from './messageOrder'
import type { Message } from './types'

const item = (id: string, sequence?: number, role: Message['role'] = 'agent', at = 200): Message => ({
  id,
  sequence,
  role,
  at,
  sessionId: 'current',
  text: id,
  status: 'done',
})

it('同毫秒使用数据库次序，角色和随机 ID 不参与仲裁；旧时刻先于新时刻', () => {
  const ordered = [item('z-old', 40, 'user', 199), item('b', 12), item('r', 13), item('a', 14, 'user'), item('q')]
  expect([...ordered].reverse().sort(compareMessages)).toEqual(ordered)
})

it('即使临时助手占据旧 Map 的第一个位置，旧协议拉取仍以整页原有顺序为准', () => {
  const user = item('z-user', undefined, 'user'),
    reply = item('a-agent')
  const current = [{ ...reply, text: '半句', status: 'streaming' }, item('earlier', undefined, 'agent', 100)]
  expect(mergeMessagePage(current, [user, reply]).map((m) => m.id)).toEqual(['earlier', 'z-user', 'a-agent'])
  expect(mergeMessagePage(current, [user, reply])[2].text).toBe('a-agent')
  expect(current[0].text).toBe('半句')
})
