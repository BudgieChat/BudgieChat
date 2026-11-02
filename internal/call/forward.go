package call

import (
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"golang.org/x/time/rate"
)

// lateWindow is how far behind the newest number a packet may still go out. SRTP on
// the way in lets nothing older than this through.
const lateWindow = 64

// Numbers a listener's stream may skip, a second and at once. Past this the numbers go
// on from the last one: only a sender that makes them up gets here, and big gaps would
// cost a listener its rollover counter and Pion's resend buffer its time. Real loss
// skips far less: a screen sends about 115 packets a second.
const gapRate, gapBurst = 2000, 1024

// rewriter keeps one outgoing track a single unbroken RTP stream while the voice
// behind it changes. Only the writer of the listener touches it.
type rewriter struct {
	clock   uint32 // RTP units per second
	started bool
	src     int64
	seqOff  uint16
	tsOff   uint32
	lastSeq uint16
	lastTS  uint32
	lastAt  time.Time
	used    uint64 // bit n: lastSeq-n is closed, it went out or belongs to an earlier source
	gaps    *rate.Limiter
}

// apply returns the seq and timestamp to send. A new source continues right after
// the last packet, with the time that passed since then added to the timestamp.
// switched is true on the first packet of a new source.
//
// ok is false for a packet that must not go out: every number goes out once, as the
// same number with other content reuses the SRTP nonce (RFC 7714, 8.4). Resends to a
// listener come from Pion's own buffer and do not pass here.
func (r *rewriter) apply(src int64, seq uint16, ts uint32, now time.Time) (outSeq uint16, outTS uint32, switched, ok bool) {
	jumped := false
	if r.started && r.src == src {
		gap := int16(seq+r.seqOff-r.lastSeq) - 1
		jumped = gap > 0 && !r.gaps.AllowN(now, int(gap))
	}
	if !r.started || r.src != src || jumped {
		if r.started {
			r.seqOff = r.lastSeq + 1 - seq
			elapsed := uint32(now.Sub(r.lastAt).Seconds() * float64(r.clock))
			r.tsOff = r.lastTS + max(elapsed, 1) - ts
			switched = !jumped
		} else {
			r.gaps = rate.NewLimiter(gapRate, gapBurst)
		}
		r.src = src
		r.started = true
		r.used = ^uint64(0)
		r.lastSeq = seq + r.seqOff - 1 // so the first packet counts as newest
	}
	outSeq, outTS = seq+r.seqOff, ts+r.tsOff
	if ahead := int16(outSeq - r.lastSeq); ahead > 0 {
		r.lastSeq, r.lastTS, r.lastAt = outSeq, outTS, now
		r.used = r.used<<ahead | 1
		return outSeq, outTS, switched, true
	}
	// a late packet does not move the point a next source continues from
	back := r.lastSeq - outSeq
	if back >= lateWindow || r.used&(1<<back) != 0 {
		return outSeq, outTS, switched, false
	}
	r.used |= 1 << back
	return outSeq, outTS, switched, true
}

// slot is one outgoing track of a listener: a voice, or the screen.
type slot struct {
	track interface{ WriteRTP(*rtp.Packet) error }
	rw    rewriter
}

// packet is one forwarded RTP packet. The payload is shared between listeners
// and must not change; the header is a copy for each.
type packet struct {
	slot    *slot
	src     int64
	header  rtp.Header
	payload []byte
}

// write rewrites the header for the slot and sends. Called only by the listener's writer.
func (p *packet) write(now time.Time) error {
	seq, ts, switched, ok := p.slot.rw.apply(p.src, p.header.SequenceNumber, p.header.Timestamp, now)
	if !ok {
		return nil
	}
	h := p.header
	h.SequenceNumber, h.Timestamp = seq, ts
	if switched && p.slot.rw.clock == audioClock {
		h.Marker = true // a talkspurt starts here
	}
	return p.slot.track.WriteRTP(&rtp.Packet{Header: h, Payload: p.payload})
}

// keyframes spaces PLI requests to a sender. A request inside the gap is not lost:
// wait says when to send it, and later requests join that one.
type keyframes struct {
	last    time.Time
	pending bool
}

func (k *keyframes) ask(now time.Time, gap time.Duration) (send bool, wait time.Duration) {
	if k.pending {
		return false, 0
	}
	if since := now.Sub(k.last); !k.last.IsZero() && since < gap {
		k.pending = true
		return false, gap - since
	}
	k.last = now
	return true, 0
}

// fire is the end of a wait from ask.
func (k *keyframes) fire(now time.Time) {
	k.pending = false
	k.last = now
}

// resendLimit caps the packets one connection can ask for again. A NACK of 16 bytes
// names many packets, so without this any viewer can make the server send a lot
// of data to it.
type resendLimit struct {
	interceptor.NoOp
	limit *rate.Limiter
}

type resendLimitFactory struct{}

func (resendLimitFactory) NewInterceptor(string) (interceptor.Interceptor, error) {
	return &resendLimit{limit: rate.NewLimiter(resendRate, resendBurst)}, nil
}

// BindRTCPReader drops whole RTCP messages that ask for too much. Something it cannot
// parse goes on; the next reader in the chain deals with that.
func (l *resendLimit) BindRTCPReader(reader interceptor.RTCPReader) interceptor.RTCPReader {
	return interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		for {
			n, attrs, err := reader.Read(b, a)
			if err != nil {
				return n, attrs, err
			}
			pkts, err := rtcp.Unmarshal(b[:n])
			if err != nil {
				return n, attrs, nil
			}
			if asked := resendsAsked(pkts); asked == 0 || l.limit.AllowN(time.Now(), asked) {
				return n, attrs, nil
			}
		}
	})
}

func resendsAsked(pkts []rtcp.Packet) int {
	asked := 0
	for _, pkt := range pkts {
		if nack, ok := pkt.(*rtcp.TransportLayerNack); ok {
			for _, pair := range nack.Nacks {
				asked += len(pair.PacketList())
			}
		}
	}
	return asked
}
