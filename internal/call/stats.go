package call

import (
	"log/slog"
	"runtime"
	"time"
)

const (
	statsGap   = 5 * time.Second // a client sends every 10 seconds; more often is dropped
	loadEvery  = 30 * time.Second
	maxStatLen = 160
	maxEvents  = 800 // a client notes 20 at most
)

// statKeys are what a client's call_stats may put in the log, in this order. The frame
// comes from a browser, so nothing else gets through and every value is a number, a
// flag or a short text. PROTOCOL.md "Calls" says what they mean.
var statKeys = []string{
	"status", "muted", "sharing", "hidden", "nettype",
	"net", "cand", "rtt_ms", "out_kbps",
	"mic_pkts", "up_loss_pct", "up_jitter_ms", "up_rtt_ms", "mic_level", "erl", "erle", "aec", "ns", "agc",
	"in_pkts", "in_lost", "in_jitter_ms", "conceal_pct", "buffer_ms",
	"v_pkts", "v_lost", "v_fps", "v_w", "v_frames", "v_dropped", "v_freezes", "v_freeze_ms", "v_kbps", "v_nack", "v_pli",
	"s_fps", "s_w", "s_kbps", "s_retrans", "s_nack", "s_pli", "s_quality",
	"events", "ua",
}

func statAttrs(stats map[string]any) []any {
	var attrs []any
	for _, k := range statKeys {
		switch v := stats[k].(type) {
		case float64, bool:
			attrs = append(attrs, k, v)
		case string:
			limit := maxStatLen
			if k == "events" {
				limit = maxEvents
			}
			attrs = append(attrs, k, v[:min(len(v), limit)])
		}
	}
	return attrs
}

func logStats(channel, user int64, session string, stats map[string]any) {
	attrs := append([]any{"channel", channel, "user", user, "session", session}, statAttrs(stats)...)
	slog.Info("call stats", attrs...)
}

// logLoad is what the whole server is doing while any call runs. CPU and network are
// left to the machine's own tools (sar).
func (m *Manager) logLoad(rooms, peers int) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	slog.Info("call load", "rooms", rooms, "people", peers, "goroutines", runtime.NumGoroutine(),
		"heap_mb", mem.HeapAlloc>>20, "sys_mb", mem.Sys>>20,
		"queue_drops", m.queueDrops.Swap(0), "over_limit", m.overLimit.Swap(0))
}
