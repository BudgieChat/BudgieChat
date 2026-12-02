// A build of the app: "1.0.0" and the store's build number (iOS buildNumber, Android versionCode).
export type AppVersion = { version: string; build?: number | null }

// Is the app older than the oldest one the cloud still lets in? The version goes
// part by part, the build counts only when both sides have one. Anything unreadable
// lets the app in: a typo on the cloud must not lock every phone out.
export function outdated(app: AppVersion, min: AppVersion): boolean {
  const a = parts(app.version)
  const m = parts(min.version)

  if (!a || !m) return false

  for (let i = 0; i < Math.max(a.length, m.length); i++) {
    const d = (a[i] ?? 0) - (m[i] ?? 0)

    if (d) return d < 0
  }

  if (min.build == null || app.build == null) return false

  return app.build < min.build
}

const parts = (v: string) => (/^\d+(\.\d+)*$/.test(v) ? v.split('.').map(Number) : null)
