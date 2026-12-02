package call

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/transport/v5/packetio"
	"github.com/pion/webrtc/v4"
	"golang.org/x/net/netutil"
	"golang.org/x/time/rate"

	"github.com/budgiechat/budgiechat/internal/realtime"
)

const (
	maxPacket = 1500
	// voiced: a level of 50 dBov or louder in this many packets in a row is speech
	voiceLevel    = 50
	voicedPackets = 3
	queueLen      = 256 // packets waiting for one listener; more are dropped
	// about 500 kbps for a voice and 2 Mbps for a screen, which clients cap at 1 Mbps;
	// a keyframe may burst
	audioRate, audioBurst = 64 << 10, 128 << 10
	videoRate, videoBurst = 250 << 10, 625 << 10
	// packets one connection may ask to have sent again; the screen is about 115 a second
	resendRate, resendBurst = 200, 400
	// TCP connections open at the same time on the media port, before any login
	maxTCPConns  = 512
	strangerTime = 5 * time.Second // a TCP connection without a call's first message goes
	// one address (an IPv6 /64) gets this many of maxTCPConns, so one host cannot take them all
	// ponytail: a crowd behind one NAT on TCP shares it; raise it if offices hit it
	maxTCPPerSource = 32
	// a first message with a ufrag no call has; pion's own default is 30s
	unknownUfragTime = 500 * time.Millisecond
	// what waits for a slow viewer on TCP, about one keyframe. Past it packets are lost;
	// ponytail: kernel buffers come on top, so a viewer on TCP below the media rate
	// can be some seconds late. A socket buffer cap goes here if that shows up.
	tcpWriteBuffer = 256 << 10
	// buffers a connection can make the server keep, one for each RTP or RTCP stream it
	// sends. Chrome needs 8 whatever the size of the call; each costs memory until close.
	maxStreams     = 32
	rtpBufferSize  = 1000 * 1000
	rtcpBufferSize = 100 * 1000
	lostBufferSize = 1500
)

var (
	opus = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: audioClock, Channels: 2,
		SDPFmtpLine: "minptime=10;useinbandfec=1;usedtx=1"}
	vp8 = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: videoClock}
)

// engine is the Pion setup shared by all connections.
type engine struct {
	media    *webrtc.MediaEngine
	registry *interceptor.Registry
	settings webrtc.SettingEngine
}

// newEngine sets up Pion. VP8 is the one video codec: an SFU cannot transcode, and
// every client decodes it. The server is ICE lite: it never sends connectivity
// checks, so it does not touch the private addresses of clients (some hosts treat that
// as a network scan) and needs no candidates from them.
func newEngine(cfg Config, udp net.PacketConn, tcp net.Listener) (*engine, error) {
	me := &webrtc.MediaEngine{}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: opus, PayloadType: 111}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: vp8, PayloadType: 96}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	if err := me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	reg := &interceptor.Registry{}
	// before the responder, so a request over the limit never reaches it
	reg.Add(resendLimitFactory{})
	// resends for the screen come from 256 packets kept per viewer, about two seconds
	if err := webrtc.ConfigureNackWithOptions(me, reg, nil, nack.ResponderSize(256)); err != nil {
		return nil, err
	}
	if err := webrtc.ConfigureRTCPReports(reg); err != nil {
		return nil, err
	}
	// feedback for the sender's bitrate. Going down there is none: a slow viewer loses
	// packets. Its keyframe requests reach the sharer at most every keyframeGap.
	if err := webrtc.ConfigureTWCCSender(me, reg); err != nil {
		return nil, err
	}
	se := webrtc.SettingEngine{}
	se.SetLite(true)
	// lite needs no client candidates, so no .local lookups and no listener per peer
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetICETimeouts(5*time.Second, 15*time.Second, 2*time.Second)
	se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, udp))
	// the port is open to anyone, so a stranger's connection does not stay long
	se.SetICETCPMux(ice.NewTCPMuxDefault(ice.TCPMuxParams{
		Listener:                     netutil.LimitListener(perSource(tcp, maxTCPPerSource), maxTCPConns),
		ReadBufferSize:               8,
		WriteBufferSize:              tcpWriteBuffer,
		FirstStunBindTimeout:         strangerTime,
		AliveDurationForConnFromStun: unknownUfragTime,
	}))
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6, webrtc.NetworkTypeTCP4, webrtc.NetworkTypeTCP6})
	se.SetIncludeLoopbackCandidate(cfg.Loopback)
	if len(cfg.PublicIPs) > 0 {
		err := se.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{External: cfg.PublicIPs,
			AsCandidateType: webrtc.ICECandidateTypeHost, Mode: webrtc.ICEAddressRewriteAppend})
		if err != nil {
			return nil, err
		}
	}
	return &engine{media: me, registry: reg, settings: se}, nil
}

// sourceLimit closes a new connection when its address already holds max open ones.
type sourceLimit struct {
	net.Listener
	max  int
	mu   sync.Mutex
	open map[string]int
}

func perSource(l net.Listener, max int) net.Listener {
	return &sourceLimit{Listener: l, max: max, open: map[string]int{}}
}

func (l *sourceLimit) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		key := sourceKey(c.RemoteAddr())
		l.mu.Lock()
		over := l.open[key] >= l.max
		if !over {
			l.open[key]++
		}
		l.mu.Unlock()
		if over {
			c.Close()
			continue
		}
		return &sourceConn{Conn: c, l: l, key: key}, nil
	}
}

func (l *sourceLimit) done(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[key]--; l.open[key] <= 0 {
		delete(l.open, key)
	}
}

// sourceKey is the ip, or its /64 for IPv6: one host often has a whole /64.
// An IPv4-mapped address counts as IPv4.
func sourceKey(a net.Addr) string {
	t, ok := a.(*net.TCPAddr)
	if !ok {
		return a.String()
	}
	if v4 := t.IP.To4(); v4 != nil {
		return v4.String()
	}
	return t.IP.Mask(net.CIDRMask(64, 128)).String()
}

type sourceConn struct {
	net.Conn
	l    *sourceLimit
	key  string
	once sync.Once
}

func (c *sourceConn) Close() error {
	c.once.Do(func() { c.l.done(c.key) })
	return c.Conn.Close()
}

// newBuffers returns a buffer factory that lets one connection have maxStreams of
// them. Pion opens buffers for every SSRC a client's packets name and keeps them
// until the connection closes; over means a client that makes numbers up.
func newBuffers(over func()) func(packetio.BufferPacketType, uint32) io.ReadWriteCloser {
	var streams atomic.Int32
	return func(kind packetio.BufferPacketType, _ uint32) io.ReadWriteCloser {
		b := packetio.NewBuffer()
		size := rtpBufferSize
		if kind == packetio.RTCPBufferPacket {
			size = rtcpBufferSize
		}
		if streams.Add(1) > maxStreams {
			size = lostBufferSize
			over()
		}
		b.SetLimitSize(size)
		return streamBuffer{b}
	}
}

// streamBuffer is what srtp makes for itself when it has no factory: a packetio
// buffer in the shape it wants.
type streamBuffer struct{ *packetio.Buffer }

func (b streamBuffer) Read(p []byte) (int, error) {
	n, _, err := b.Buffer.Read(p, nil)
	return n, err
}

func (b streamBuffer) Write(p []byte) (int, error) { return b.Buffer.Write(p, nil) }

func (b streamBuffer) ReadWithAttributes(p []byte, a packetio.Attributes) (int, packetio.Attributes, error) {
	return b.Buffer.Read(p, a)
}

func (b streamBuffer) WriteWithAttributes(p []byte, a packetio.Attributes) (int, error) {
	return b.Buffer.Write(p, a)
}

// sections is the media of an offer by mid: the client's mic and screen, three
// voices, the screen at mid 5, then the rest of the voices.
var sections = func() []string {
	s := []string{"audio", "video", "audio", "audio", "audio", "video"}
	for range audioSlots - 3 {
		s = append(s, "audio")
	}
	return s
}()

// checkAnswer refuses an answer that is not for our fixed tracks. Pion takes any
// valid SDP, and some of it (a section left out, two SSRCs in a section) crashes a
// goroutine of its own, out of reach of recover: one client would take the server down.
func checkAnswer(answer string) error {
	var d sdp.SessionDescription
	if err := d.UnmarshalString(answer); err != nil {
		return err
	}
	kinds := sections
	if len(d.MediaDescriptions) != len(kinds) {
		return fmt.Errorf("%d media sections", len(d.MediaDescriptions))
	}
	for i, md := range d.MediaDescriptions {
		if md.MediaName.Media != kinds[i] {
			return fmt.Errorf("section %d is %s", i, md.MediaName.Media)
		}
		if mid, _ := md.Attribute("mid"); mid != strconv.Itoa(i) {
			return fmt.Errorf("section %d has mid %q", i, mid)
		}
		ssrc := ""
		for _, a := range md.Attributes {
			switch a.Key {
			case "ssrc":
				id, _, _ := strings.Cut(a.Value, " ")
				if ssrc != "" && ssrc != id {
					return fmt.Errorf("section %d has more than one ssrc", i)
				}
				ssrc = id
			case "ssrc-group", "rid", "simulcast":
				return fmt.Errorf("section %d has %s", i, a.Key)
			}
		}
	}
	return nil
}

// peer is one participant: their connection and tracks. Fields without a note
// are set before the peer is shared and do not change.
type peer struct {
	m       *Manager
	user    int64
	sock    uint64
	id      int64
	session string
	pc      *webrtc.PeerConnection
	ice     *webrtc.ICETransport
	room    *room // set by insertLocked, before the answer lets media start
	voices  [audioSlots]*slot
	screen  *slot
	queue   chan packet
	done    chan struct{}
	once    sync.Once

	// guarded by Manager.mu
	joinedAt   time.Time
	socketLost time.Time
	answered   bool
	connected  bool
	muted      bool
	assign     [audioSlots]int64
	statsAt    time.Time

	spoke       atomic.Int64 // nanos since monoBase of the last speech
	screenTrack atomic.Pointer[webrtc.TrackRemote]

	voiceIn, screenIn, overLimit, queueDrops atomic.Int64
}

// monoBase keeps speech times on the monotonic clock, so a wall clock step cannot age them.
var monoBase = time.Now()

func (p *peer) speak(now time.Time) {
	p.spoke.Store(max(1, int64(now.Sub(monoBase))))
}

func (p *peer) spokeAt() time.Time {
	if ns := p.spoke.Load(); ns != 0 {
		return monoBase.Add(time.Duration(ns))
	}
	return time.Time{}
}

// newPeer builds the connection and its one offer. Candidates are in the offer:
// with the media ports open they are ready at once, so nothing trickles.
func (m *Manager) newPeer(s realtime.Socket, id int64, muted bool) (*peer, string, error) {
	p := &peer{m: m, user: s.User, sock: s.ID, id: id, session: strconv.FormatInt(id, 10), muted: muted,
		queue: make(chan packet, queueLen), done: make(chan struct{})}
	se := m.engine.settings
	var overOnce sync.Once
	se.BufferFactory = newBuffers(func() {
		overOnce.Do(func() {
			slog.Warn("call: too many streams", "user", s.User)
			// on its own goroutine: Pion is in the middle of a read here
			go p.m.removePeer(p, endFailed)
		})
	})
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m.engine.media), webrtc.WithInterceptorRegistry(m.engine.registry), webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, "", err
	}
	p.pc = pc
	offer, err := p.negotiate()
	if err != nil {
		p.close()
		return nil, "", err
	}
	m.wg.Go(p.writeLoop)
	return p, offer, nil
}

func (p *peer) negotiate() (string, error) {
	recv := webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}
	if _, err := p.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, recv); err != nil {
		return "", err
	}
	if _, err := p.pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, recv); err != nil {
		return "", err
	}
	addVoices := func(from, to int) error {
		for i := from; i < to; i++ {
			s, err := p.addSlot(opus, audioClock, "voice"+strconv.Itoa(i), false)
			if err != nil {
				return err
			}
			p.voices[i] = s
		}
		return nil
	}
	// clients find the screen at mid 5, so the voices past the third come after it
	if err := addVoices(0, 3); err != nil {
		return "", err
	}
	s, err := p.addSlot(vp8, videoClock, "screen", true)
	if err != nil {
		return "", err
	}
	p.screen = s
	if err := addVoices(3, audioSlots); err != nil {
		return "", err
	}
	p.pc.OnTrack(p.onTrack)
	p.pc.OnConnectionStateChange(p.onState)

	offer, err := p.pc.CreateOffer(nil)
	if err != nil {
		return "", err
	}
	gathered := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(offer); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		return "", errors.New("gathering candidates took too long")
	}
	return p.pc.LocalDescription().SDP, nil
}

func (p *peer) addSlot(codec webrtc.RTPCodecCapability, clock uint32, id string, video bool) (*slot, error) {
	track, err := webrtc.NewTrackLocalStaticRTP(codec, id, "budgie")
	if err != nil {
		return nil, err
	}
	tr, err := p.pc.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return nil, err
	}
	p.ice = tr.Sender().Transport().ICETransport()
	p.m.wg.Go(func() { p.readRTCP(tr.Sender(), video) })
	return &slot{track: track, rw: rewriter{clock: clock}}, nil
}

func (p *peer) close() {
	p.once.Do(func() {
		close(p.done)
		if err := p.pc.Close(); err != nil {
			slog.Debug("call: close", "user", p.user, "err", err)
		}
	})
}

func (p *peer) onState(st webrtc.PeerConnectionState) {
	switch st {
	case webrtc.PeerConnectionStateConnected:
		p.m.connected(p)
	case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
		// Disconnected is left alone: networks hiccup and ICE recovers by itself or
		// goes on to Failed. After our own close this finds the peer gone.
		p.m.removePeer(p, endFailed)
	}
}

// transport says if media runs over udp or tcp.
func (p *peer) transport() string {
	pair, err := p.ice.GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil {
		return "unknown"
	}
	return pair.Local.Protocol.String()
}

// guard keeps a bug in one call from taking the server down.
func guard(what string, user int64) {
	if r := recover(); r != nil {
		slog.Error("call: panic", "in", what, "user", user, "err", r, "stack", string(debug.Stack()))
	}
}

// onTrack is the read loop of an incoming track. Pion runs it in its own goroutine.
func (p *peer) onTrack(track *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
	defer guard("read", p.user)
	if track.Kind() == webrtc.RTPCodecTypeAudio {
		p.readVoice(track, audioLevelID(recv))
		return
	}
	p.screenTrack.Store(track)
	p.readScreen(track)
	p.screenTrack.CompareAndSwap(track, nil)
}

// audioLevelID is the header extension id the client chose, 0 if it has none.
func audioLevelID(recv *webrtc.RTPReceiver) int {
	for _, e := range recv.GetParameters().HeaderExtensions {
		if e.URI == sdp.AudioLevelURI {
			return e.ID
		}
	}
	return 0
}

// read returns the next packet within the limit, in bytes. A client that sends more
// loses packets; only it notices. pkt's payload points into buf.
func (p *peer) read(track *webrtc.TrackRemote, buf []byte, limit *rate.Limiter, pkt *rtp.Packet) (time.Time, error) {
	for {
		n, _, err := track.Read(buf)
		if errors.Is(err, io.ErrShortBuffer) {
			continue
		}
		if err != nil {
			return time.Time{}, err
		}
		now := time.Now()
		if !limit.AllowN(now, n) {
			p.overLimit.Add(1)
			p.m.overLimit.Add(1)
			continue
		}
		if pkt.Unmarshal(buf[:n]) == nil {
			return now, nil
		}
	}
}

func (p *peer) readVoice(track *webrtc.TrackRemote, levelID int) {
	buf := make([]byte, maxPacket)
	limit := rate.NewLimiter(audioRate, audioBurst)
	var pkt rtp.Packet
	voiced := 0
	for {
		now, err := p.read(track, buf, limit, &pkt)
		if err != nil {
			return
		}
		p.voiceIn.Add(1)
		if voiced = nextVoiced(voiced, pkt.GetExtension(uint8(levelID)), levelID, len(pkt.Payload)); voiced >= voicedPackets {
			p.speak(now)
		}
		if rt := p.room.routes.Load(); rt != nil {
			forward(p.id, &pkt, rt.audio[p])
		}
	}
}

// nextVoiced counts packets with speech. A client without the extension counts as
// speaking whenever it sends real audio; DTX keeps silence down to tiny packets.
func nextVoiced(voiced int, ext []byte, levelID, payload int) int {
	if levelID == 0 {
		if payload > 10 {
			return voiced + 1
		}
		return 0
	}
	var level rtp.AudioLevelExtension
	if level.Unmarshal(ext) != nil || level.Level > voiceLevel {
		return 0
	}
	return voiced + 1
}

func (p *peer) readScreen(track *webrtc.TrackRemote) {
	buf := make([]byte, maxPacket)
	limit := rate.NewLimiter(videoRate, videoBurst)
	var pkt rtp.Packet
	for {
		if _, err := p.read(track, buf, limit, &pkt); err != nil {
			return
		}
		p.screenIn.Add(1)
		// only the sharer's screen goes out; the seat is given by the server
		if rt := p.room.routes.Load(); rt != nil && rt.sharer == p {
			forward(p.id, &pkt, rt.screen)
		}
	}
}

// forward queues the packet for each listener and never blocks: nobody waits for a
// listener whose connection is stuck, past tcpWriteBuffer it only loses packets. A
// packet nobody hears costs no allocation.
func forward(src int64, pkt *rtp.Packet, outs []out) {
	if len(outs) == 0 {
		return
	}
	h := pkt.Header
	h.Extension, h.ExtensionProfile, h.Extensions, h.CSRC = false, 0, nil, nil
	payload := bytes.Clone(pkt.Payload)
	for _, o := range outs {
		select {
		case o.to.queue <- packet{slot: o.slot, src: src, header: h, payload: payload}:
		default:
			o.to.queueDrops.Add(1)
			o.to.m.queueDrops.Add(1)
		}
	}
}

// writeLoop sends the listener's packets. It is the only goroutine that writes to
// this peer's slots, so the rewriters need no lock.
func (p *peer) writeLoop() {
	defer guard("write", p.user)
	for {
		select {
		case <-p.done:
			return
		case pkt := <-p.queue:
			// an error here is a closing connection; onState deals with that
			pkt.write(time.Now())
		}
	}
}

// readRTCP drains what a viewer says about a track; interceptors need the reads to
// serve resends. A keyframe request goes to the sharer, spaced out.
func (p *peer) readRTCP(sender *webrtc.RTPSender, video bool) {
	defer guard("rtcp", p.user)
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		if video && wantsKeyframe(pkts) {
			if r := p.currentRoom(); r != nil {
				p.m.keyframe(r)
			}
		}
	}
}

func (p *peer) currentRoom() *room {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	return p.room
}

func wantsKeyframe(pkts []rtcp.Packet) bool {
	for _, pkt := range pkts {
		switch pkt.(type) {
		case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
			return true
		}
	}
	return false
}

func (p *peer) requestKeyframe() {
	defer guard("keyframe", p.user)
	if t := p.screenTrack.Load(); t != nil {
		p.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: uint32(t.SSRC())}})
	}
}
