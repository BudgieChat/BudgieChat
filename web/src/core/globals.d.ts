// The few globals every runtime has. The DOM lib stays off, so core cannot use a browser API.
declare function setTimeout(f: () => void, ms?: number): unknown
declare function clearTimeout(id: unknown): void
declare function setInterval(f: () => void, ms?: number): unknown
declare function clearInterval(id: unknown): void
declare function queueMicrotask(f: () => void): void
