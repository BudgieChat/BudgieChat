// A store without a framework. subscribe follows Svelte's store contract, and React's
// useSyncExternalStore(subscribe, get) works too. State is replaced, never changed in place,
// so what did not change keeps its reference.
export interface Store<T> {
  get(): T
  set(patch: Partial<T>): void
  subscribe(f: (value: T) => void): () => void
}

export function createStore<T>(initial: T): Store<T> {
  let value = initial
  let queued = false
  const subs = new Set<(value: T) => void>()

  // one call per tick, so a sync page of 500 messages is one render
  const flush = () => {
    queued = false

    for (const f of [...subs]) f(value)
  }

  return {
    get: () => value,
    set(patch) {
      value = { ...value, ...patch }

      if (queued) return

      queued = true
      queueMicrotask(flush)
    },
    subscribe(f) {
      subs.add(f)
      f(value)

      return () => {
        subs.delete(f)
      }
    },
  }
}
