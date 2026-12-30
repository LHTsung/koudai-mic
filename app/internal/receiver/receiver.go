// Package receiver 在單一 UDP port 上接受手機的 WebRTC 連線，不需要信令伺服器：
// 手機照 QR code 自己組出 answer，電腦端則從第一個通過驗證的 STUN 封包反推出 offer。
package receiver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"koudaimic/internal/audio"
	"koudaimic/internal/config"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/logging"
	"github.com/pion/webrtc/v4"
)

const (
	maxPending     = 4
	pendingTimeout = 10 * time.Second
	silenceTimeout = 5 * time.Second
	byeFlush       = 150 * time.Millisecond // 讓 bye 有時間送出去再關連線
	maxName        = 40
)

type State struct {
	Connected bool
	Phone     string
	Muted     bool
}

type peer struct {
	ufrag     string
	pc        *webrtc.PeerConnection
	dc        *webrtc.DataChannel
	conn      *peerConn
	jitter    *audio.Jitter
	created   time.Time
	last      atomic.Int64
	connected bool
	phone     string
	muted     bool
}

type Receiver struct {
	conn   *net.UDPConn
	ufrag  string
	pwd    string
	cert   webrtc.Certificate
	done   chan struct{}
	once   sync.Once
	wg     sync.WaitGroup // loop 與 reap
	ending sync.WaitGroup // 正在收尾的連線
	events chan State

	playing atomic.Pointer[peer] // 給聲音執行緒讀，不必等 mu

	mu     sync.Mutex
	closed bool
	peers  map[string]*peer         // 以手機的 ufrag 為準；一支手機可能從多個位址打來
	addrs  map[netip.AddrPort]*peer // 已驗證過的來源位址
	gone   map[string]time.Time     // 剛結束的 ufrag，避免殘留封包又把連線建回來
	active *peer
}

// Listen 綁定 UDP。c.UDPPort 被占用時會在允許範圍內找下一個，並寫回 c（由呼叫者存檔）。
func Listen(c *config.Config, bind net.IP) (*Receiver, error) {
	cert, err := webrtc.CertificateFromPEM(c.Certificate + c.PrivateKey)
	if err != nil {
		return nil, err
	}
	var conn *net.UDPConn
	span := config.MaxPort - config.MinPort + 1
	for i := range span {
		port := config.MinPort + (c.UDPPort-config.MinPort+i)%span
		if conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: bind, Port: port}); err == nil {
			c.UDPPort = port
			break
		}
	}
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadBuffer(1 << 20)
	r := &Receiver{
		conn: conn, ufrag: c.Ufrag, pwd: c.Pwd, cert: *cert,
		done: make(chan struct{}), events: make(chan State, 1),
		peers: map[string]*peer{}, addrs: map[netip.AddrPort]*peer{}, gone: map[string]time.Time{},
	}
	r.wg.Add(2)
	go r.loop()
	go r.reap()
	return r, nil
}

// Events 只保留最新狀態，讀得慢也不會拿到過期的。
func (r *Receiver) Events() <-chan State { return r.events }

func (r *Receiver) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.peers)
}

func (r *Receiver) emit() {
	var s State
	if p := r.active; p != nil {
		s = State{true, p.phone, p.muted}
	}
	select {
	case <-r.events:
	default:
	}
	r.events <- s
}

func (r *Receiver) loop() {
	defer r.wg.Done()
	buf := make([]byte, 2048)
	for {
		n, from, err := r.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Windows 會把對方的 ICMP port unreachable 回報成讀取錯誤，socket 仍然可用。
			time.Sleep(time.Millisecond)
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if p := r.route(buf[:n], from); p != nil {
			p.last.Store(time.Now().UnixNano())
			p.conn.deliver(buf[:n], from)
		}
	}
}

func (r *Receiver) route(b []byte, from netip.AddrPort) *peer {
	r.mu.Lock()
	p := r.addrs[from]
	r.mu.Unlock()
	if p != nil {
		return p
	}
	remote, ok := Authenticate(b, r.ufrag, r.pwd)
	if !ok {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	if p = r.peers[remote]; p == nil {
		if _, dead := r.gone[remote]; dead {
			return nil
		}
		pending := 0
		for _, v := range r.peers {
			if !v.connected {
				pending++
			}
		}
		if pending >= maxPending {
			return nil
		}
		var err error
		if p, err = r.newPeer(remote); err != nil {
			return nil
		}
		r.peers[remote] = p
	}
	r.addrs[from] = p
	return p
}

func (r *Receiver) newPeer(remote string) (_ *peer, err error) {
	jitter, err := audio.New()
	if err != nil {
		return nil, err
	}
	conn := newPeerConn(r.conn)
	p := &peer{ufrag: remote, conn: conn, jitter: jitter, created: time.Now(), phone: "手機"}
	defer func() {
		if err != nil {
			if p.pc != nil {
				go p.pc.Close()
			}
			conn.Close()
			jitter.Close()
		}
	}()

	se := webrtc.SettingEngine{LoggerFactory: &logging.DefaultLoggerFactory{
		Writer: io.Discard, DefaultLogLevel: logging.LogLevelDisabled, ScopeLevels: map[string]logging.LogLevel{},
	}}
	se.SetLite(true)
	se.SetICECredentials(r.ufrag, r.pwd)
	se.SetICEUDPMux(conn)
	se.SetIncludeLoopbackCandidate(true)
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled) // 不然 pion 會另外監聽 UDP 5353
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	// 事先拿不到手機的憑證指紋；身分已由 STUN 的密碼驗過。
	se.DisableCertificateFingerprintVerification(true)
	if err = se.SetAnsweringDTLSRole(webrtc.DTLSRoleServer); err != nil {
		return nil, err
	}
	se.SetHandleUndeclaredSSRCWithoutAnswer(true)

	// 手機用哪個 payload type 送 Opus 無法事先得知，整個動態範圍都收。
	me := &webrtc.MediaEngine{}
	for pt := firstPT; pt <= lastPT; pt++ {
		if err = me.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: opusFmtp,
			},
			PayloadType: webrtc.PayloadType(pt),
		}, webrtc.RTPCodecTypeAudio); err != nil {
			return nil, err
		}
	}
	// 接收報告會讓瀏覽器知道掉包率，它才會在 Opus 裡加上 FEC。
	reg := &interceptor.Registry{}
	if err = webrtc.ConfigureRTCPReports(reg); err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se), webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(reg))
	if p.pc, err = api.NewPeerConnection(webrtc.Configuration{Certificates: []webrtc.Certificate{r.cert}}); err != nil {
		return nil, err
	}
	id, negotiated := uint16(0), true
	if p.dc, err = p.pc.CreateDataChannel("ctl", &webrtc.DataChannelInit{ID: &id, Negotiated: &negotiated}); err != nil {
		return nil, err
	}
	p.dc.OnMessage(func(m webrtc.DataChannelMessage) { r.onMessage(p, m.Data) })
	p.pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) { r.onState(p, s) })
	p.pc.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			pkt, _, err := t.ReadRTP()
			if err != nil {
				return
			}
			p.jitter.Push(audio.Packet{
				Sequence: pkt.SequenceNumber, Timestamp: pkt.Timestamp, Payload: pkt.Payload, Arrival: time.Now(),
			})
		}
	})

	if err = p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer(remote)}); err != nil {
		return nil, err
	}
	answer, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return nil, err
	}
	if err = p.pc.SetLocalDescription(answer); err != nil {
		return nil, err
	}
	return p, nil
}

// onMessage 處理手機的控制訊息。DTLS 一完成 data channel 就能用，
// 可能比連線狀態的通知還早，所以尚未 active 時也要記下來。
func (r *Receiver) onMessage(p *peer, data []byte) {
	if len(data) > 4096 {
		return
	}
	var m struct {
		T    string `json:"t"`
		Name string `json:"name"`
		On   bool   `json:"on"`
	}
	if json.Unmarshal(data, &m) != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.peers[p.ufrag] != p {
		return
	}
	switch m.T {
	case "hello":
		name := []rune(strings.TrimSpace(m.Name))
		if len(name) == 0 {
			return
		}
		p.phone = string(name[:min(len(name), maxName)])
	case "mute":
		p.muted = m.On
		p.jitter.Mute(m.On)
	case "bye":
		r.remove(p, "")
		return
	default:
		return
	}
	if r.active == p {
		r.emit()
	}
}

func (r *Receiver) onState(p *peer, s webrtc.PeerConnectionState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.peers[p.ufrag] != p {
		return
	}
	switch s {
	case webrtc.PeerConnectionStateConnected:
		if r.active == p {
			return
		}
		p.connected = true
		old := r.active
		r.active = p
		r.playing.Store(p)
		if old != nil {
			r.remove(old, "replaced")
		}
		r.emit()
	case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
		r.remove(p, "")
	}
}

// remove 需持有 mu。why 不是空字串時先通知手機。
func (r *Receiver) remove(p *peer, why string) {
	if r.peers[p.ufrag] != p {
		return
	}
	delete(r.peers, p.ufrag)
	for a, v := range r.addrs {
		if v == p {
			delete(r.addrs, a)
		}
	}
	r.gone[p.ufrag] = time.Now()
	if r.active == p {
		r.active = nil
		r.playing.Store(nil)
		r.emit()
	}
	r.ending.Add(1)
	go func() {
		defer r.ending.Done()
		if why != "" {
			b, _ := json.Marshal(map[string]string{"t": "bye", "why": why})
			if p.dc.SendText(string(b)) == nil {
				time.Sleep(byeFlush)
			}
		}
		_ = p.pc.Close()
		p.conn.Close()
		p.jitter.Close()
	}()
}

func (r *Receiver) reap() {
	defer r.wg.Done()
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-r.done:
			return
		case now := <-t.C:
			r.mu.Lock()
			for _, p := range r.peers {
				if p.connected && now.Sub(time.Unix(0, p.last.Load())) > silenceTimeout ||
					!p.connected && now.Sub(p.created) > pendingTimeout {
					r.remove(p, "")
				}
			}
			for u, at := range r.gone {
				if now.Sub(at) > 30*time.Second {
					delete(r.gone, u)
				}
			}
			r.mu.Unlock()
		}
	}
}

// Read 供播放端拉取聲音，永遠填滿 dst。
func (r *Receiver) Read(dst []float32, rate int) audio.Stats {
	p := r.playing.Load()
	if p == nil {
		clear(dst)
		return audio.Stats{}
	}
	p.jitter.Read(dst, rate, time.Now())
	return p.jitter.Stats()
}

// Disconnect 請目前的手機離線，QR code 仍然有效。
func (r *Receiver) Disconnect() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil {
		r.remove(r.active, "closed")
	}
}

// Close 通知手機後釋放 port；回傳時 port 已可重新綁定。
func (r *Receiver) Close() error {
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		for _, p := range r.peers {
			why := ""
			if p.connected {
				why = "closed"
			}
			r.remove(p, why)
		}
		r.mu.Unlock()
		close(r.done)
		// 等 bye 送出；pion 若關得慢也不讓整個程式卡住。
		flushed := make(chan struct{})
		go func() { r.ending.Wait(); close(flushed) }()
		select {
		case <-flushed:
		case <-time.After(2 * time.Second):
		}
		r.conn.Close()
		r.wg.Wait()
	})
	return nil
}

const (
	firstPT  = 96
	lastPT   = 127
	opusFmtp = "minptime=10;useinbandfec=1"
)

// offer 合成手機那一端的 SDP，欄位要和 docs/app.js 的 buildAnswer 對得上（mid 0/1、opus、SCTP）。
func offer(ufrag string) string {
	var pts []string
	for pt := firstPT; pt <= lastPT; pt++ {
		pts = append(pts, fmt.Sprint(pt))
	}
	common := []string{
		"c=IN IP4 0.0.0.0", "a=ice-ufrag:" + ufrag,
		// 手機的 ICE 密碼未知；ICE-lite 不會主動檢查對方，所以用不到。
		"a=ice-pwd:unknownRemotePassword000000000000",
		"a=fingerprint:sha-256 " + strings.TrimSuffix(strings.Repeat("00:", 32), ":"),
		"a=setup:actpass",
	}
	l := []string{"v=0", "o=- 1 1 IN IP4 0.0.0.0", "s=-", "t=0 0", "a=group:BUNDLE 0 1"}
	l = append(l, "m=audio 9 UDP/TLS/RTP/SAVPF "+strings.Join(pts, " "))
	l = append(l, common...)
	l = append(l, "a=mid:0", "a=sendonly", "a=rtcp-mux")
	for _, pt := range pts {
		l = append(l, "a=rtpmap:"+pt+" opus/48000/2", "a=fmtp:"+pt+" "+opusFmtp)
	}
	l = append(l, "m=application 9 UDP/DTLS/SCTP webrtc-datachannel")
	l = append(l, common...)
	l = append(l, "a=mid:1", "a=sctp-port:5000", "a=max-message-size:16384", "")
	return strings.Join(l, "\r\n")
}
