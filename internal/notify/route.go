package notify

import "time"

// Device is one open socket of a user, as routing sees it.
type Device struct {
	Session    int64
	Mobile     bool
	Locked     bool
	Foreground bool
	Idle       time.Duration // since the last input; desktops only
}

// Route picks the one session that shows the notification, so the user is not
// bothered everywhere at once:
//   - the desktop in use with the latest input,
//   - else a mobile app in the foreground (an in app banner),
//   - else the connected desktop with the latest input, for its notification center.
//
// active says if the user is at a device right now. Session 0 means no socket.
func Route(devices []Device, routeIdle time.Duration) (session int64, active bool) {
	var desk, phone, idle *Device
	for i := range devices {
		d := &devices[i]
		switch {
		case d.Mobile:
			if d.Foreground && phone == nil {
				phone = d
			}
		case !d.Locked && d.Idle < routeIdle:
			if desk == nil || d.Idle < desk.Idle {
				desk = d
			}
		default:
			if idle == nil || d.Idle < idle.Idle {
				idle = d
			}
		}
	}
	switch {
	case desk != nil:
		return desk.Session, true
	case phone != nil:
		return phone.Session, true
	case idle != nil:
		return idle.Session, false
	}
	return 0, false
}

// RunAt is when the worker first looks at a new job. A user at a device gets
// escalateAfter to read it there before the phone buzzes; anyone else gets a
// short debounce, so a quick read from another device wins the race.
func RunAt(now time.Time, active bool, escalateAfter, debounce time.Duration) time.Time {
	if active {
		return now.Add(escalateAfter)
	}
	return now.Add(debounce)
}
