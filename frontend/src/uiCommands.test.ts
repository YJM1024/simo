import { afterEach, expect, it } from 'vitest'
import { decodeUIState, dismissedThemeRevision, dismissThemeRevision } from './uiCommands'

afterEach(() => sessionStorage.clear())

it('界面命令只接受正式作用域、版本和已有可执行的值', () => {
  expect(decodeUIState({ sessionId: 'main', revision: 0 })).toMatchObject({ sessionId: 'main', revision: 0 })
  expect(decodeUIState({ sessionId: 'child', revision: 2, theme: 'system', themeRevision: 1, layout: 'compact',
    changed: 'panel', panel: 'tasks', page: 'workbench' })).toMatchObject({
    sessionId: 'child', revision: 2, theme: 'system', themeRevision: 1, layout: 'compact', changed: 'panel', panel: 'tasks',
  })
  expect(decodeUIState({ sessionId: '', revision: 1 })).toBeNull()
  expect(decodeUIState({ sessionId: 'main', revision: -1 })).toBeNull()
  expect(decodeUIState({ sessionId: 'main', revision: 5.5 })).toBeNull()
  expect(decodeUIState({ sessionId: 'main', revision: 2, themeRevision: 3, layout: 'unknown', changed: 'nav', page: '/tmp' }))
    .toMatchObject({ themeRevision: undefined, layout: undefined, changed: undefined, page: undefined })
})

it('用户手动接管的命令版本按当前标签和会话保留', () => {
  expect(dismissedThemeRevision('main')).toBeUndefined()
  dismissThemeRevision('main', 1)
  dismissThemeRevision('own-child', 7)
  expect(dismissedThemeRevision('main')).toBe(1)
  expect(dismissedThemeRevision('own-child')).toBe(7)
  expect(dismissedThemeRevision('other-child')).toBeUndefined()
})
