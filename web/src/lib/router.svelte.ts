import { matchRoute } from './route'

// router.path follows the address bar; pages read it through currentRoute().
export const router = $state({ path: location.pathname, search: location.search })

addEventListener('popstate', () => {
  router.path = location.pathname
  router.search = location.search
})

// path may carry a query (/search?q=...); routes match the pathname only
export function navigate(path: string, replace = false) {
  if (path === location.pathname + location.search) return
  history[replace ? 'replaceState' : 'pushState'](null, '', path)
  router.path = location.pathname
  router.search = location.search
}

export function currentRoute() {
  return matchRoute(router.path)
}

// followLink lets plain <a href="/..."> links change the page without a reload.
// Files, new tabs and modified clicks are left to the browser.
export function followLink(e: MouseEvent) {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
    return
  const a = (e.target as Element).closest('a')
  if (!a || a.target || a.hasAttribute('download') || a.origin !== location.origin) return
  if (a.pathname.startsWith('/api/')) return
  e.preventDefault()
  navigate(a.pathname + a.search)
}
