// Times for reminders and do not disturb, in the user's own time zone.
// The server gets them as utc.

export function hoursFromNow(h: number, now = new Date()): Date {
  return new Date(now.getTime() + h * 3600_000)
}

export function tomorrowAt9(now = new Date()): Date {
  const d = new Date(now)

  d.setDate(d.getDate() + 1)
  d.setHours(9, 0, 0, 0)

  return d
}

// the next monday, a week on when today is monday
export function nextMondayAt9(now = new Date()): Date {
  const d = new Date(now)

  d.setDate(d.getDate() + ((8 - d.getDay()) % 7 || 7))
  d.setHours(9, 0, 0, 0)

  return d
}

export function presets(now = new Date()): { label: string; at: Date }[] {
  return [
    { label: 'In 20 minutes', at: new Date(now.getTime() + 20 * 60_000) },
    { label: 'In 1 hour', at: hoursFromNow(1, now) },
    { label: 'In 3 hours', at: hoursFromNow(3, now) },
    { label: 'Tomorrow 9:00', at: tomorrowAt9(now) },
    { label: 'Next Monday 9:00', at: nextMondayAt9(now) },
  ]
}

// fromLocalInput reads a datetime-local value as local time; null when empty or bad
export function fromLocalInput(value: string): Date | null {
  if (!value) return null

  const d = new Date(value) // no zone in the string: local time

  return isNaN(d.getTime()) ? null : d
}
