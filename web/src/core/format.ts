// Small display helpers.

export function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`

  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`

  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

// badge is a count for a badge; past 999 the exact number does not help.
export function badge(n: number): string {
  return n > 999 ? '999+' : String(n)
}

// clock is the time alone, for messages under a day label.
export function clock(iso: string): string {
  return new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
}

// shortClock drops AM/PM, for the narrow time column of a grouped message
export function shortClock(iso: string): string {
  return new Intl.DateTimeFormat([], { hour: 'numeric', minute: '2-digit' })
    .formatToParts(new Date(iso))
    .filter((p) => p.type !== 'dayPeriod')
    .map((p) => p.value)
    .join('')
    .trim()
}

export function sameDay(a: string, b: string): boolean {
  return new Date(a).toDateString() === new Date(b).toDateString()
}

// dayLabel names the day of a message list: Today, Yesterday or the date.
export function dayLabel(iso: string): string {
  const d = new Date(iso)
  const today = new Date()
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1)

  if (d.toDateString() === today.toDateString()) return 'Today'

  if (d.toDateString() === yesterday.toDateString()) return 'Yesterday'

  return d.toLocaleDateString([], {
    weekday: 'long',
    day: 'numeric',
    month: 'long',
    year: d.getFullYear() === today.getFullYear() ? undefined : 'numeric',
  })
}

// formatTime shows the time for today and the date too for older messages.
export function formatTime(iso: string): string {
  const d = new Date(iso)
  const time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })

  if (d.toDateString() === new Date().toDateString()) return time

  return d.toLocaleDateString([], { day: 'numeric', month: 'short', year: 'numeric' }) + ' ' + time
}
