import { afterEach, expect, test, vi } from 'vitest'
import { keepInView } from './viewport'

afterEach(() => vi.unstubAllGlobals())

test('the app follows what is seen, but not while pinched in', () => {
  const listeners: Record<string, () => void> = {}
  const seen = {
    height: 800,
    offsetTop: 0,
    scale: 1,
    addEventListener: (name: string, f: () => void) => (listeners[name] = f),
  }
  const vars: Record<string, string> = {}
  vi.stubGlobal('window', { visualViewport: seen })
  vi.stubGlobal('document', {
    documentElement: { style: { setProperty: (k: string, v: string) => (vars[k] = v) } },
  })
  keepInView()
  expect(vars).toEqual({ '--seen-height': '800px', '--seen-top': '0px' })

  // the keyboard opens and the browser slides the page up
  seen.height = 500
  seen.offsetTop = 120
  listeners.resize()
  expect(vars).toEqual({ '--seen-height': '500px', '--seen-top': '120px' })

  seen.scale = 2
  seen.height = 250
  listeners.resize()
  expect(vars['--seen-height']).toBe('500px')
})
