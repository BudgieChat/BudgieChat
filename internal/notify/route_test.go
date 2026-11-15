package notify

import (
	"testing"
	"time"
)

func TestRoute(t *testing.T) {
	min := time.Minute
	mac := Device{Session: 1, Idle: 10 * time.Second}
	macIdle := Device{Session: 2, Idle: 5 * min}
	macLocked := Device{Session: 3, Locked: true, Idle: 30 * time.Second}
	web := Device{Session: 4, Idle: time.Second}
	phone := Device{Session: 5, Mobile: true, Foreground: true}
	phoneAway := Device{Session: 6, Mobile: true}

	tests := []struct {
		name    string
		devices []Device
		session int64
		active  bool
	}{
		{"no socket", nil, 0, false},
		{"desktop in use", []Device{mac}, 1, true},
		{"the desktop with the latest input wins", []Device{mac, web}, 4, true},
		{"desktop in use beats the phone", []Device{phone, mac}, 1, true},
		{"idle desktop: the phone in front gets it", []Device{macIdle, phone}, 5, true},
		{"locked desktop counts as idle", []Device{macLocked, phone}, 5, true},
		{"only idle desktops: latest input, not active", []Device{macIdle, macLocked}, 3, false},
		{"phone in background only", []Device{phoneAway}, 0, false},
		{"background phone and idle desktop", []Device{phoneAway, macIdle}, 2, false},
		{"idle exactly the route time is idle", []Device{{Session: 7, Idle: 2 * min}}, 7, false},
	}
	for _, tt := range tests {
		session, active := Route(tt.devices, 2*min)
		if session != tt.session || active != tt.active {
			t.Errorf("%s: got %d %v, want %d %v", tt.name, session, active, tt.session, tt.active)
		}
	}
}

func TestRunAt(t *testing.T) {
	now := time.Now()
	if got := RunAt(now, true, 2*time.Minute, 10*time.Second); !got.Equal(now.Add(2 * time.Minute)) {
		t.Errorf("active: %v", got.Sub(now))
	}
	if got := RunAt(now, false, 2*time.Minute, 10*time.Second); !got.Equal(now.Add(10 * time.Second)) {
		t.Errorf("away: %v", got.Sub(now))
	}
}
