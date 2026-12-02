package call

import (
	"errors"
	"github.com/pion/srtp/v3"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func TestPickActive(t *testing.T) {
	now := time.Unix(1000, 0)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	hold := 1500 * time.Millisecond

	cases := []struct {
		name  string
		prev  []int64
		cands []candidate
		want  []int64
	}{
		{"small call: everyone, even silent", nil,
			[]candidate{{id: 2}, {id: 1}}, []int64{1, 2}},
		{"keeps its order", []int64{2, 1},
			[]candidate{{id: 1}, {id: 2}}, []int64{2, 1}},
		{"muted one leaves a place", []int64{2, 1},
			[]candidate{{id: 1}}, []int64{1}},
		{"speaker takes the place of the quietest", []int64{1, 2},
			[]candidate{{id: 1, speakAt: ago(time.Minute)}, {id: 2, speakAt: ago(10 * time.Second)}, {id: 3, speakAt: ago(0)}},
			[]int64{3, 2}},
		{"every speaker gets a place, past quiet too", []int64{1, 2},
			[]candidate{{id: 1, speakAt: ago(time.Second)}, {id: 2, speakAt: ago(0)}, {id: 3, speakAt: ago(0)}, {id: 4, speakAt: ago(0)}, {id: 5}},
			[]int64{1, 2, 3, 4}},
		{"silence does not take a place", []int64{1, 2},
			[]candidate{{id: 1}, {id: 2}, {id: 3, speakAt: ago(time.Minute)}},
			[]int64{1, 2}},
		{"a speaker moves ahead of the quiet", []int64{1, 2},
			[]candidate{{id: 1, speakAt: ago(time.Minute)}, {id: 2, speakAt: ago(0)}},
			[]int64{2, 1}},
		{"speakers do not change places among themselves", []int64{1, 2},
			[]candidate{{id: 1, speakAt: ago(time.Second)}, {id: 2, speakAt: ago(0)}},
			[]int64{1, 2}},
		{"two new speakers, most recent first", nil,
			[]candidate{{id: 1, speakAt: ago(time.Second)}, {id: 2, speakAt: ago(0)}, {id: 3}},
			[]int64{2, 1}},
	}
	for _, c := range cases {
		if got := pickActive(c.prev, c.cands, now, 2, hold); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestAssignSlots(t *testing.T) {
	cases := []struct {
		name string
		prev [audioSlots]int64
		want []int64
		self int64
		out  [audioSlots]int64
	}{
		{"fills in order", [audioSlots]int64{}, []int64{1, 2}, 9, [audioSlots]int64{1, 2, 0}},
		{"never your own voice", [audioSlots]int64{}, []int64{9, 1}, 9, [audioSlots]int64{1, 0, 0}},
		{"a voice stays in its slot", [audioSlots]int64{0, 2, 0}, []int64{1, 2}, 9, [audioSlots]int64{1, 2, 0}},
		{"a gone voice frees its slot", [audioSlots]int64{1, 2, 3}, []int64{3, 4}, 9, [audioSlots]int64{4, 0, 3}},
		{"the speaker hears three others", [audioSlots]int64{}, []int64{9, 1, 2, 3}, 9, [audioSlots]int64{1, 2, 3}},
		{"four speakers all fit", [audioSlots]int64{}, []int64{1, 2, 3, 4}, 9, [audioSlots]int64{1, 2, 3, 4}},
	}
	for _, c := range cases {
		if got := assignSlots(c.prev, c.want, c.self); got != c.out {
			t.Errorf("%s: got %v, want %v", c.name, got, c.out)
		}
	}
}

func TestRewriterKeepsOneStream(t *testing.T) {
	now := time.Unix(1000, 0)
	r := rewriter{clock: audioClock}
	seq, ts, sw, _ := r.apply(1, 100, 5000, now)
	if seq != 100 || ts != 5000 || sw {
		t.Fatalf("first packet changed: %d %d %v", seq, ts, sw)
	}
	seq, ts, _, _ = r.apply(1, 101, 5960, now.Add(20*time.Millisecond))
	if seq != 101 || ts != 5960 {
		t.Fatalf("same source changed: %d %d", seq, ts)
	}

	// another source with numbers far away goes on right after the last packet,
	// one second later on the clock
	seq, ts, sw, _ = r.apply(2, 40000, 900000, now.Add(1020*time.Millisecond))
	if !sw || seq != 102 || ts != 5960+audioClock {
		t.Fatalf("switch: %d %d %v", seq, ts, sw)
	}
	if seq, ts, sw, _ = r.apply(2, 40001, 900960, now.Add(1040*time.Millisecond)); sw || seq != 103 || ts != 5960+audioClock+960 {
		t.Fatalf("after switch: %d %d %v", seq, ts, sw)
	}

	// a late packet does not move the point the next source continues from
	r.apply(2, 40003, 902880, now.Add(1045*time.Millisecond))
	if seq, _, _, ok := r.apply(2, 40002, 901920, now.Add(1050*time.Millisecond)); !ok || seq != 104 {
		t.Fatalf("late: %d %v", seq, ok)
	}
	if seq, _, _, _ = r.apply(3, 7, 7, now.Add(1060*time.Millisecond)); seq != 106 {
		t.Fatalf("next source after a late packet: %d", seq)
	}

	// numbers wrap around
	w := rewriter{clock: audioClock}
	w.apply(1, 65535, 0, now)
	if seq, _, _, _ := w.apply(1, 0, 960, now); seq != 0 {
		t.Fatalf("wrap: %d", seq)
	}
	if seq, _, sw, _ := w.apply(2, 500, 0, now); seq != 1 || !sw {
		t.Fatalf("switch after a wrap: %d", seq)
	}
}

func TestLatePacketDoesNotTakeAnEarlierSourcesNumber(t *testing.T) {
	now := time.Unix(1000, 0)
	r := rewriter{clock: audioClock}
	r.apply(1, 100, 0, now)
	if seq, _, _, ok := r.apply(2, 500, 0, now); !ok || seq != 101 {
		t.Fatalf("switch: %d %v", seq, ok)
	}
	if seq, _, _, ok := r.apply(2, 499, 0, now); ok {
		t.Fatalf("a late packet went out as %d, the number of source 1", seq)
	}
	// late inside what this source has used is fine: the number was skipped
	r.apply(2, 502, 0, now)
	if seq, _, _, ok := r.apply(2, 501, 0, now); !ok || seq != 102 {
		t.Fatalf("late inside the source: %d %v", seq, ok)
	}
	if _, _, _, ok := r.apply(2, 501, 0, now); ok {
		t.Fatal("the same number went out twice")
	}
	// going back to a source starts it over, its old numbers are gone
	r.apply(1, 200, 0, now)
	if _, _, _, ok := r.apply(1, 199, 0, now); ok {
		t.Fatal("a late packet from before the switch back went out")
	}
	// a jump past half the number space looks old to SRTP, so it goes too. What comes
	// after it can be a sender's next lap of numbers, with other content.
	if _, _, _, ok := r.apply(1, 200+40000, 0, now); ok {
		t.Fatal("a huge jump went out")
	}
	if _, _, _, ok := r.apply(1, 200, 0, now); ok {
		t.Fatal("an old number went out again")
	}
	// too late for the window
	r.apply(1, 300, 0, now)
	if _, _, _, ok := r.apply(1, 300-64, 0, now); ok {
		t.Fatal("a packet past the window went out")
	}
	if _, _, _, ok := r.apply(1, 300-63, 0, now); !ok {
		t.Fatal("a packet inside the window was dropped")
	}
}

func testSRTP(t *testing.T, opts ...srtp.ContextOption) *srtp.Context {
	t.Helper()
	c, err := srtp.CreateContext(make([]byte, 16), make([]byte, 12), srtp.ProtectionProfileAeadAes128Gcm, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func testRTP(t *testing.T, seq uint16, ts uint32, payload []byte) []byte {
	t.Helper()
	b, err := (&rtp.Packet{Header: rtp.Header{Version: 2, SSRC: 1234, SequenceNumber: seq, Timestamp: ts, PayloadType: 111}, Payload: payload}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Whatever a sender does with its numbers, no nonce goes out twice. The payload is
// all zeros, so a repeat shows as the same ciphertext.
func TestNoSRTPNonceGoesOutTwice(t *testing.T) {
	for _, starts := range [][3]uint64{{10, 30000, 65000}, {60000, 65000, 70000}, {32760, 32770, 5}} {
		enc := testSRTP(t)
		rng := rand.New(rand.NewPCG(starts[0], starts[1]))
		now := time.Unix(1000, 0)
		r := rewriter{clock: audioClock}
		next := map[int64]uint64{1: starts[0], 2: starts[1], 3: starts[2]}
		sent := map[string]bool{}
		src := int64(1)
		zeros := make([]byte, 16)
		for range 200_000 {
			if rng.IntN(50) == 0 {
				src = rng.Int64N(3) + 1
			}
			// mostly in order, sometimes late or a resend, sometimes a jump
			seq := next[src]
			next[src]++
			switch rng.IntN(20) {
			case 0:
				seq -= uint64(rng.IntN(100))
			case 1:
				next[src] += uint64(rng.IntN(50000))
			}
			out, ts, _, ok := r.apply(src, uint16(seq), 0, now)
			if !ok {
				continue
			}
			b, err := enc.EncryptRTP(nil, testRTP(t, out, ts, zeros), nil)
			if err != nil {
				t.Fatal(err)
			}
			key := string(b[12:28])
			if sent[key] {
				t.Fatalf("a nonce went out again, number %d, seq %d of source %d", out, seq, src)
			}
			sent[key] = true
		}
	}
}

// A sender that jumps ahead must not cost the listener the voices that follow, even
// when the listener loses all of its packets.
func TestJumpsDoNotBreakTheStreamForTheListener(t *testing.T) {
	for _, step := range []uint16{32000, 1024} {
		enc, dec := testSRTP(t), testSRTP(t, srtp.SRTPReplayProtection(64))
		now := time.Unix(1000, 0)
		r := rewriter{clock: audioClock}
		send := func(src int64, seq uint16, lost bool) {
			t.Helper()
			out, ts, _, ok := r.apply(src, seq, 0, now)
			if !ok {
				return
			}
			b, err := enc.EncryptRTP(nil, testRTP(t, out, ts, []byte{1, 2, 3}), nil)
			if err != nil {
				t.Fatal(err)
			}
			if lost {
				return
			}
			if _, err := dec.DecryptRTP(nil, b, nil); err != nil {
				t.Fatalf("step %d: seq %d of source %d as %d: %v", step, seq, src, out, err)
			}
		}
		seq := uint16(100)
		send(1, seq, false)
		for range 1000 {
			seq += step
			now = now.Add(200 * time.Microsecond)
			send(1, seq, true)
		}
		for i := range uint16(100) {
			send(2, 7000+i, false)
		}
	}
}

func TestGapsAreLimited(t *testing.T) {
	now := time.Unix(1000, 0)
	r := rewriter{clock: audioClock}
	r.apply(1, 100, 0, now)
	// a gap goes out as it is, so a listener can ask for the packets
	if seq, _, sw, _ := r.apply(1, 100+1025, 0, now); seq != 100+1025 || sw {
		t.Fatalf("a gap of 1024: %d %v", seq, sw)
	}
	// the limit is used up: the numbers go on, and it is no new source
	if seq, _, sw, _ := r.apply(1, 3000, 0, now); seq != 100+1026 || sw {
		t.Fatalf("over the limit: %d %v", seq, sw)
	}
	now = now.Add(time.Second)
	if seq, _, _, _ := r.apply(1, 3000+1001, 0, now); seq != 100+1026+1001 {
		t.Fatalf("a second later: %d", seq)
	}
	// one gap over the burst goes on from the last number however long the wait
	now = now.Add(time.Minute)
	s := rewriter{clock: audioClock}
	s.apply(1, 100, 0, now)
	if seq, _, _, _ := s.apply(1, 100+1026, 0, now); seq != 101 {
		t.Fatalf("a gap of 1025: %d", seq)
	}
}

func TestPacketOverTheWindowIsNotSent(t *testing.T) {
	w := &writes{}
	s := &slot{track: w, rw: rewriter{clock: audioClock}}
	now := time.Unix(1000, 0)
	send := func(src int64, seq uint16) {
		p := packet{slot: s, src: src, header: rtp.Header{SequenceNumber: seq}}
		if err := p.write(now); err != nil {
			t.Fatal(err)
		}
	}
	send(1, 100)
	send(2, 500)
	send(2, 499)
	if !slices.Equal(w.seqs, []uint16{100, 101}) {
		t.Fatalf("went out: %v", w.seqs)
	}
}

type writes struct{ seqs []uint16 }

func (w *writes) WriteRTP(p *rtp.Packet) error {
	w.seqs = append(w.seqs, p.SequenceNumber)
	return nil
}

func TestStatsLetOnlyKnownKeysThrough(t *testing.T) {
	attrs := statAttrs(map[string]any{
		"rtt_ms": 42.0, "aec": true, "net": "udp", "made_up": "secret", "mic_level": map[string]any{"a": 1},
		"ua": strings.Repeat("x", 1000), "cand": 7.0,
	})
	got := map[string]any{}
	for i := 0; i < len(attrs); i += 2 {
		got[attrs[i].(string)] = attrs[i+1]
	}
	if got["rtt_ms"] != 42.0 || got["aec"] != true || got["net"] != "udp" || got["cand"] != 7.0 {
		t.Fatalf("known keys: %v", got)
	}
	if _, ok := got["made_up"]; ok {
		t.Fatal("an unknown key got through")
	}
	if _, ok := got["mic_level"]; ok {
		t.Fatal("a value that is not plain got through")
	}
	if len(got["ua"].(string)) != maxStatLen {
		t.Fatalf("long text: %d", len(got["ua"].(string)))
	}
	long := statAttrs(map[string]any{"events": strings.Repeat("mic_stopped@1793615494,", 100)})
	if len(long[1].(string)) != maxEvents {
		t.Fatalf("events: %d", len(long[1].(string)))
	}
}

func TestKeyframesAreSpacedNotLost(t *testing.T) {
	now := time.Unix(1000, 0)
	var k keyframes
	if send, _ := k.ask(now, time.Second); !send {
		t.Fatal("first request waits")
	}
	send, wait := k.ask(now.Add(200*time.Millisecond), time.Second)
	if send || wait != 800*time.Millisecond {
		t.Fatalf("in the gap: %v %v", send, wait)
	}
	if send, wait = k.ask(now.Add(300*time.Millisecond), time.Second); send || wait != 0 {
		t.Fatalf("joins the waiting one: %v %v", send, wait)
	}
	k.fire(now.Add(time.Second))
	if send, wait = k.ask(now.Add(1500*time.Millisecond), time.Second); send || wait != 500*time.Millisecond {
		t.Fatalf("after fire: %v %v", send, wait)
	}
	k.fire(now.Add(2 * time.Second))
	if send, _ = k.ask(now.Add(3*time.Second), time.Second); !send {
		t.Fatal("past the gap")
	}
}

func TestNextVoiced(t *testing.T) {
	ext := func(level uint8) []byte {
		b, err := rtp.AudioLevelExtension{Level: level}.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if got := nextVoiced(2, ext(30), 1, 50); got != 3 {
		t.Fatalf("loud: %d", got)
	}
	if got := nextVoiced(2, ext(90), 1, 50); got != 0 {
		t.Fatalf("quiet: %d", got)
	}
	if got := nextVoiced(2, nil, 1, 50); got != 0 {
		t.Fatalf("no extension on the packet: %d", got)
	}
	if got := nextVoiced(2, nil, 0, 50); got != 3 {
		t.Fatalf("client without the extension, real audio: %d", got)
	}
	if got := nextVoiced(2, nil, 0, 3); got != 0 {
		t.Fatalf("client without the extension, DTX: %d", got)
	}
}

type fakeRTCP struct{ msgs [][]byte }

func (f *fakeRTCP) Read(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
	if len(f.msgs) == 0 {
		return 0, nil, errors.New("closed")
	}
	n := copy(b, f.msgs[0])
	f.msgs = f.msgs[1:]
	return n, a, nil
}

func marshalRTCP(t *testing.T, pkts ...rtcp.Packet) []byte {
	t.Helper()
	b, err := rtcp.Marshal(pkts)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Asking for many packets again costs a viewer almost nothing; the limit keeps the
// price for the server small too.
func TestResendsAreLimited(t *testing.T) {
	big := &rtcp.TransportLayerNack{MediaSSRC: 1}
	for i := range 20 {
		big.Nacks = append(big.Nacks, rtcp.NackPair{PacketID: uint16(i * 20), LostPackets: 0xffff}) // 17 packets each
	}
	if got := resendsAsked([]rtcp.Packet{big, &rtcp.ReceiverReport{}}); got != 340 {
		t.Fatalf("asked: %d", got)
	}
	in, err := resendLimitFactory{}.NewInterceptor("")
	if err != nil {
		t.Fatal(err)
	}
	report, nack := marshalRTCP(t, &rtcp.ReceiverReport{}), marshalRTCP(t, big)
	broken := []byte{1, 2, 3}
	src := &fakeRTCP{msgs: [][]byte{nack, nack, report, broken}}
	r := in.BindRTCPReader(src)
	buf := make([]byte, 1500)
	sizes := []int{}
	for {
		n, _, err := r.Read(buf, nil)
		if err != nil {
			break
		}
		sizes = append(sizes, n)
	}
	// the first request fits the burst, the second is dropped, others always pass
	if !slices.Equal(sizes, []int{len(nack), len(report), len(broken)}) {
		t.Fatalf("read: %v", sizes)
	}
}

func TestWantsKeyframe(t *testing.T) {
	if wantsKeyframe([]rtcp.Packet{&rtcp.ReceiverReport{}}) {
		t.Fatal("a report is no request")
	}
	if !wantsKeyframe([]rtcp.Packet{&rtcp.ReceiverReport{}, &rtcp.PictureLossIndication{}}) || !wantsKeyframe([]rtcp.Packet{&rtcp.FullIntraRequest{}}) {
		t.Fatal("request missed")
	}
}
