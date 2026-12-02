// Desktop notifications while the tab is open. Core decides what to show and when;
// this shows it with the Notification API and opens its channel on a click.
import type { Notifier } from '@budgiechat/core'
import { channelPath } from './route'
import { navigate } from './router.svelte'

// The Notification API needs https or localhost.
export const supported = typeof Notification !== 'undefined' && isSecureContext

export const notifications = $state({
  permission: supported ? Notification.permission : ('denied' as NotificationPermission),
})

export async function askPermission() {
  notifications.permission = await Notification.requestPermission()
}

const shown = new Map<string, Notification>() // key -> notification

export const notifier: Notifier = {
  show(n) {
    if (notifications.permission !== 'granted') return
    shown.get(n.key)?.close()
    const note = new Notification(n.title, {
      body: n.body,
      tag: n.key, // a newer one replaces the older one
    })
    note.onclick = () => {
      window.focus()
      if (n.channelId) navigate(channelPath(n.channelId, n.rootId))
      note.close()
    }
    shown.set(n.key, note)
  },
  // removes what another device or tab has read
  close(key) {
    shown.get(key)?.close()
    shown.delete(key)
  },
}
