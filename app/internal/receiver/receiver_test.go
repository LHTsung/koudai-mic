package receiver

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"koudaimic/internal/config"

	"github.com/kazzmir/opus-go/opus"
	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// 測試全部只綁 loopback，不會觸發 Windows 防火牆視窗。
var loopback = net.IPv4(127, 0, 0, 1)

func start(t *testing.T) (*Receiver, *config.Config) {
	t.Helper()
	c, err := config.Load(filepath.Join(t.TempDir(), "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := Listen(c, loopback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r, c
}

func binding(t *testing.T, user, pwd string) []byte {
	t.Helper()
	m, err := stun.Build(stun.TransactionID, stun.BindingRequest, stun.NewUsername(user),
		stun.NewShortTermIntegrity(pwd), stun.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	return m.Raw
}

func TestAuthenticate(t *testing.T) {
	const u, p = "abcd1234", "ABCDEFGHIJKLMNOPQRSTUVWXYZ012345"
	if got, ok := Authenticate(binding(t, u+":Phone+/9", p), u, p); !ok || got != "Phone+/9" {
		t.Fatal("正確的密碼應該通過")
	}
	noMI, _ := stun.Build(stun.TransactionID, stun.BindingRequest, stun.NewUsername(u+":phone"))
	tampered := binding(t, u+":phone", p)
	tampered[len(tampered)-30] ^= 1
	for name, b := range map[string][]byte{
		"密碼錯":        binding(t, u+":phone", p+"x"),
		"ufrag 錯":    binding(t, "other:phone", p),
		"SDP 注入":     binding(t, u+":phone\r\na=x", p),
		"多一個冒號":      binding(t, u+":phone:x", p),
		"沒有對方 ufrag": binding(t, u, p),
		"沒有簽章":       noMI.Raw,
		"被竄改":        tampered,
		"亂碼":         []byte("hello"),
		"空的":         nil,
	} {
		if _, ok := Authenticate(b, u, p); ok {
			t.Errorf("%s 不該通過", name)
		}
	}
}

func TestWrongPasswordCreatesNoStateAndNoReply(t *testing.T) {
	r, c := start(t)
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: loopback, Port: c.UDPPort})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for range 50 {
		_, _ = conn.Write(binding(t, c.Ufrag+":phone", "wrongwrongwrongwrongwrongwrong00"))
	}
	_ = conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	if n, err := conn.Read(make([]byte, 1500)); err == nil {
		t.Fatalf("不該回應，卻收到 %d bytes", n)
	}
	if r.Count() != 0 || len(r.addrs) != 0 {
		t.Fatal("密碼錯誤卻建立了狀態")
	}
}

func TestPendingPeersAreLimitedAndReaped(t *testing.T) {
	r, c := start(t)
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: loopback, Port: c.UDPPort})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for i := range 10 {
		other, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: loopback, Port: c.UDPPort})
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		_, _ = other.Write(binding(t, fmt.Sprintf("%s:phone%d", c.Ufrag, i), c.Pwd))
	}
	// 同一支手機從另一個位址打來，不能算成另一條連線。
	_, _ = conn.Write(binding(t, c.Ufrag+":phone0", c.Pwd))
	time.Sleep(500 * time.Millisecond)
	if n := r.Count(); n != maxPending {
		t.Fatalf("同時未完成的連線應限制為 %d，實際 %d", maxPending, n)
	}
	r.mu.Lock()
	for _, p := range r.peers {
		p.created = p.created.Add(-pendingTimeout)
	}
	r.mu.Unlock()
	time.Sleep(700 * time.Millisecond)
	if n := r.Count(); n != 0 {
		t.Fatalf("逾時的連線沒有清掉：%d", n)
	}
}

func TestPortFallback(t *testing.T) {
	r1, c1 := start(t)
	defer r1.Close()
	c2 := *c1
	r2, err := Listen(&c2, loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if c2.UDPPort == c1.UDPPort || c2.UDPPort < config.MinPort || c2.UDPPort > config.MaxPort {
		t.Fatalf("port 應該換到範圍內的下一個：%d", c2.UDPPort)
	}
}

// phone 用 pion 扮演手機，answer 的組法比照 docs/app.js 的 buildAnswer。
type phone struct {
	pc    *webrtc.PeerConnection
	dc    *webrtc.DataChannel
	track *webrtc.TrackLocalStaticSample
	bye   chan string
	open  chan struct{}
}

func dial(t *testing.T, c *config.Config) *phone {
	t.Helper()
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(se), webrtc.WithMediaEngine(me)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	p := &phone{pc: pc, bye: make(chan string, 4), open: make(chan struct{})}
	p.track, _ = webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "a", "s")
	if _, err = pc.AddTrack(p.track); err != nil {
		t.Fatal(err)
	}
	id, neg := uint16(0), true
	p.dc, _ = pc.CreateDataChannel("ctl", &webrtc.DataChannelInit{ID: &id, Negotiated: &neg})
	p.dc.OnOpen(func() { close(p.open) })
	p.dc.OnMessage(func(m webrtc.DataChannelMessage) {
		var v struct{ T, Why string }
		if json.Unmarshal(m.Data, &v) == nil && v.T == "bye" {
			p.bye <- v.Why
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	pt := regexp.MustCompile(`a=rtpmap:(\d+) opus/48000/2`).FindStringSubmatch(offer.SDP)[1]
	cert, _ := webrtc.CertificateFromPEM(c.Certificate + c.PrivateKey)
	fps, _ := cert.GetFingerprints()
	common := []string{"c=IN IP4 0.0.0.0", "a=ice-ufrag:" + c.Ufrag, "a=ice-pwd:" + c.Pwd,
		"a=fingerprint:sha-256 " + strings.ToUpper(fps[0].Value), "a=setup:passive"}
	l := []string{"v=0", "o=- 1 1 IN IP4 0.0.0.0", "s=-", "t=0 0", "a=ice-lite", "a=group:BUNDLE 0 1", "m=audio 9 UDP/TLS/RTP/SAVPF " + pt}
	l = append(l, common...)
	l = append(l, "a=mid:0", "a=recvonly", "a=rtcp-mux", "a=rtpmap:"+pt+" opus/48000/2",
		fmt.Sprintf("a=candidate:1 1 udp 2130706431 127.0.0.1 %d typ host", c.UDPPort), "a=end-of-candidates",
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel")
	l = append(l, common...)
	l = append(l, "a=mid:1", "a=sctp-port:5000", "")
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: strings.Join(l, "\r\n")}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.open:
	case <-time.After(10 * time.Second):
		t.Fatal("手機連不上")
	}
	return p
}

func (p *phone) say(t *testing.T, m string) {
	t.Helper()
	if err := p.dc.SendText(m); err != nil {
		t.Fatal(err)
	}
}

func wait(t *testing.T, r *Receiver, what string, ok func(State) bool) State {
	t.Helper()
	timeout := time.After(8 * time.Second)
	for {
		select {
		case s := <-r.Events():
			if ok(s) {
				return s
			}
		case <-timeout:
			t.Fatalf("等不到：%s", what)
		}
	}
}

func TestPhoneLifecycle(t *testing.T) {
	r, c := start(t)
	a := dial(t, c)
	long := strings.Repeat("名", 60)
	a.say(t, `{"t":"hello","name":"`+long+`"}`)
	s := wait(t, r, "手機名稱", func(s State) bool { return s.Connected && s.Phone != "手機" })
	if s.Phone != strings.Repeat("名", maxName) {
		t.Fatalf("名稱應截成 %d 字：%q", maxName, s.Phone)
	}

	// 真的送 Opus，確認未宣告的 SSRC 也收得到聲音。
	enc, _ := opus.NewEncoder(48000, 1, opus.ApplicationVoIP)
	defer enc.Close()
	go func() {
		pcm, buf := make([]int16, 960), make([]byte, 1500)
		for i := range 100 {
			for k := range pcm {
				pcm[k] = int16(8000 * math.Sin(2*math.Pi*440*float64(i*960+k)/48000))
			}
			n, _ := enc.Encode(pcm, 960, buf)
			_ = a.track.WriteSample(media.Sample{Data: append([]byte(nil), buf[:n]...), Duration: 20 * time.Millisecond})
			time.Sleep(20 * time.Millisecond)
		}
	}()
	heard := false
	buf := make([]float32, 480)
	for range 150 {
		r.Read(buf, 48000)
		for _, v := range buf {
			heard = heard || v > .1
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !heard {
		t.Fatal("沒有收到聲音")
	}

	a.say(t, `{"t":"mute","on":true}`)
	wait(t, r, "靜音", func(s State) bool { return s.Muted })
	a.say(t, `{"t":"mute","on":false}`)
	wait(t, r, "取消靜音", func(s State) bool { return s.Connected && !s.Muted })

	b := dial(t, c)
	b.say(t, `{"t":"hello","name":"第二支"}`)
	wait(t, r, "第二支手機取代", func(s State) bool { return s.Phone == "第二支" })
	select {
	case why := <-a.bye:
		if why != "replaced" {
			t.Fatalf("原因應為 replaced：%q", why)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("第一支手機沒有收到通知")
	}

	b.say(t, `{"t":"bye"}`)
	wait(t, r, "手機離線", func(s State) bool { return !s.Connected })
	if r.Count() != 0 {
		t.Fatal("離線後仍留著連線")
	}

	d := dial(t, c)
	wait(t, r, "再次連線", func(s State) bool { return s.Connected })
	r.Close()
	select {
	case why := <-d.bye:
		if why != "closed" {
			t.Fatalf("原因應為 closed：%q", why)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("關閉時沒有通知手機")
	}
	again, err := Listen(c, loopback)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}

func TestSilentPhoneTimesOut(t *testing.T) {
	r, c := start(t)
	dial(t, c)
	wait(t, r, "連線", func(s State) bool { return s.Connected })
	r.mu.Lock()
	p := r.active
	r.mu.Unlock()
	go func() { // 手機其實還在送封包，所以要持續蓋掉時間才模擬得出斷線
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
			p.last.Store(time.Now().Add(-silenceTimeout - time.Second).UnixNano())
		}
	}()
	wait(t, r, "逾時離線", func(s State) bool { return !s.Connected })
}
