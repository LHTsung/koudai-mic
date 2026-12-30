// Package controller 是電腦端的狀態機。所有狀態都由單一 goroutine 持有，
// 碰系統的動作一律經由 Platform，測試時換成假的。
package controller

import (
	"errors"
	"log"
	"math"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"koudaimic/internal/audio"
	"koudaimic/internal/config"
	"koudaimic/internal/link"
	"koudaimic/internal/receiver"
)

// State 對應 ui/index.html 的 render()。
type State struct {
	Phase       string `json:"phase"` // setup | reboot | waiting | connected
	Cable       bool   `json:"cable"`
	Firewall    bool   `json:"firewall"`
	Busy        bool   `json:"busy"`
	QR          string `json:"qr"`
	Phone       string `json:"phone"`
	Muted       bool   `json:"muted"`
	LatencyMs   int    `json:"latencyMs"`
	MicName     string `json:"micName"`
	AutoDefault bool   `json:"autoDefault"`
	Error       string `json:"error"`
}

// Cable 是 VB-CABLE 目前的狀況。
type Cable struct {
	RenderID string // 聲音要播進去的裝置
	MicID    string // App 看到的麥克風
	MicName  string
	Disabled bool // 裝了但被停用
}

func (c Cable) Ready() bool { return c.RenderID != "" && c.MicID != "" }

var (
	ErrDeclined = errors.New("使用者拒絕提權")
	ErrDriver   = errors.New("VB-CABLE 安裝失敗")
	ErrFirewall = errors.New("防火牆規則設定失敗")
)

type Player interface {
	LatencyMS() int
	Close()
}

type Platform interface {
	devices
	Cable() (Cable, error)
	// FirewallOK 檢查規則是否存在，而且是給現在這個 exe 用的。
	FirewallOK(configured string) bool
	ExePath() string
	BootID() string
	Interfaces() ([]net.IP, error)
	Hostname() string
	// RunElevatedSetup 會跳出 UAC，等提權程序做完才回傳。
	RunElevatedSetup() error
	Play(fill func(dst []float32, rate int), onErr func(error)) Player
	OpenURL(url string)
	Copy(text string)
}

type Options struct {
	ConfigPath string
	Page       string
	Bind       net.IP // 預設 0.0.0.0
	Render     func(State)
	Level      func(float64)

	pollCable time.Duration // 測試用
	settle    time.Duration
}

type setupResult struct {
	err   error
	ready bool
}

type Controller struct {
	o    Options
	p    Platform
	cfg  *config.Config
	st   State
	url  string
	ips  []net.IP
	rx   *receiver.Receiver
	out  Player
	cab  Cable
	last State

	actions  chan [2]string
	setup    chan setupResult
	playErr  chan error
	stopping chan struct{}
	stopped  chan struct{}
	once     sync.Once

	meter   atomic.Uint64 // 最近的 RMS（float64 位元），由聲音執行緒寫入
	latency atomic.Int64
}

const vbURL = "https://www.vb-cable.com"

func Start(o Options, p Platform) (*Controller, error) {
	cfg, err := config.Load(o.ConfigPath)
	if err != nil {
		return nil, err
	}
	if o.Bind == nil {
		o.Bind = net.IPv4zero
	}
	if o.pollCable == 0 {
		o.pollCable, o.settle = 20*time.Second, time.Second
	}
	c := &Controller{
		o: o, p: p, cfg: cfg,
		actions: make(chan [2]string, 16), setup: make(chan setupResult, 1), playErr: make(chan error, 1),
		stopping: make(chan struct{}), stopped: make(chan struct{}),
	}
	c.st.AutoDefault = cfg.AutoDefault
	go c.loop()
	return c, nil
}

// Action 是介面的 goAction，任何執行緒都能呼叫。
func (c *Controller) Action(name, value string) {
	select {
	case c.actions <- [2]string{name, value}:
	case <-c.stopping:
	}
}

// Stop 還原麥克風、通知手機並釋放所有資源。
func (c *Controller) Stop() {
	c.once.Do(func() { close(c.stopping) })
	<-c.stopped
}

func (c *Controller) save() error { return config.Save(c.o.ConfigPath, c.cfg) }

func (c *Controller) loop() {
	defer close(c.stopped)
	c.begin()
	c.render(true)
	fast := time.NewTicker(100 * time.Millisecond)
	slow := time.NewTicker(5 * time.Second)
	defer fast.Stop()
	defer slow.Stop()
	ticks := 0
	for {
		var events <-chan receiver.State
		if c.rx != nil {
			events = c.rx.Events()
		}
		select {
		case <-c.stopping:
			c.disengage()
			c.stopReceiver()
			return
		case a := <-c.actions:
			c.act(a[0], a[1])
		case s := <-events:
			c.onPhone(s)
		case r := <-c.setup:
			c.onSetup(r)
		case err := <-c.playErr:
			c.onPlayback(err)
		case <-slow.C:
			c.poll()
		case <-fast.C:
			if c.st.Phase != "connected" {
				continue
			}
			lv := 0.0
			if !c.st.Muted {
				lv = audio.Level(math.Float64frombits(c.meter.Load()))
			}
			c.o.Level(lv)
			if ticks++; ticks%10 == 0 {
				c.st.LatencyMs = int(c.latency.Load())
			}
		}
		c.render(false)
	}
}

func (c *Controller) render(force bool) {
	if force || c.st != c.last {
		c.last = c.st
		c.o.Render(c.st)
	}
}

// begin 處理上次留下來的狀態，再決定從哪個畫面開始。
func (c *Controller) begin() {
	c.disengage() // 上次當掉時沒還原的麥克風
	c.check()
	if pr := c.cfg.PendingRestore; pr != nil {
		switch {
		case c.st.Cable:
			c.finishRestore()
		case pr.BootID == c.p.BootID():
			c.st.Phase = "reboot"
			return
		default:
			c.cfg.PendingRestore = nil
			c.saveLog()
			c.st.Error = "重新開機後還是找不到虛擬麥克風，請再按一次「開始準備」。"
		}
	}
	c.enter()
}

func (c *Controller) saveLog() {
	if err := c.save(); err != nil {
		log.Printf("寫入設定失敗：%v", err)
	}
}

func (c *Controller) finishRestore() {
	if err := restoreDefaults(c.p, c.cfg.PendingRestore.Defaults); err != nil {
		log.Printf("還原預設裝置失敗：%v", err)
		return // 留著，下次啟動再試
	}
	c.cfg.PendingRestore = nil
	c.saveLog()
}

func (c *Controller) check() {
	cab, err := c.p.Cable()
	if err != nil {
		log.Printf("讀取音訊裝置失敗：%v", err)
	}
	c.cab = cab
	c.st.Cable = cab.Ready()
	if cab.MicName != "" {
		c.st.MicName = cab.MicName
	}
	c.st.Firewall = c.p.FirewallOK(c.cfg.FirewallExe)
}

const disabledText = "VB-CABLE 已安裝，但在 Windows 裡被停用了。請到「設定 → 系統 → 音效 → 所有音效裝置」，把 CABLE Input 和 CABLE Output 都改成「允許」。"

// enter 依 cable 與 firewall 進入 setup 或開始等手機。缺任何一樣都不開 UDP，免得 Windows 跳防火牆視窗。
func (c *Controller) enter() {
	if !c.st.Cable || !c.st.Firewall {
		c.st.Phase = "setup"
		if !c.st.Cable && c.cab.Disabled {
			c.st.Error = disabledText
		}
		return
	}
	c.st.Phase, c.st.Error = "waiting", ""
	if c.rx == nil {
		c.listen()
	}
}

func (c *Controller) listen() {
	rx, err := receiver.Listen(c.cfg, c.o.Bind)
	if err != nil {
		log.Printf("無法開啟 UDP：%v", err)
		c.st.Error = "網路連接埠都被占用了，請關閉其他口袋麥或重新開機後再試。"
		return
	}
	c.rx = rx
	c.saveLog() // port 可能換過
	c.ips = nil
	c.refreshLink()
}

const noNetwork = "找不到區域網路。請先把電腦連上和手機相同的 Wi-Fi 或網路線。"

func (c *Controller) refreshLink() {
	ips, err := c.p.Interfaces()
	if err != nil {
		log.Printf("列舉網卡失敗：%v", err)
		return
	}
	if len(ips) == 0 {
		c.st.Error = noNetwork
		return
	}
	if c.st.Error == noNetwork {
		c.st.Error = ""
	}
	if c.st.QR != "" && slices.EqualFunc(ips, c.ips, net.IP.Equal) {
		return
	}
	c.url = link.URL(c.o.Page, c.cfg, ips, c.p.Hostname())
	qr, err := link.QR(c.url)
	if err != nil {
		log.Printf("產生 QR code 失敗：%v", err)
		return
	}
	c.ips, c.st.QR = ips, qr
}

func (c *Controller) poll() {
	switch c.st.Phase {
	case "waiting", "connected":
		if c.rx == nil {
			c.listen()
		} else {
			c.refreshLink()
		}
	case "setup", "reboot":
		if c.st.Busy {
			return
		}
		before := c.st.Cable && c.st.Firewall
		c.check()
		if c.st.Cable && c.cfg.PendingRestore != nil {
			c.finishRestore()
		}
		if c.st.Cable && c.st.Error == disabledText {
			c.st.Error = ""
		}
		if !before && c.st.Cable && (c.st.Phase == "reboot" || c.st.Firewall) {
			c.enter()
		}
	}
}

func (c *Controller) act(name, value string) {
	switch name {
	case "ready":
		c.render(true)
	case "setup":
		c.beginSetup()
	case "autoDefault":
		c.cfg.AutoDefault = value == "true"
		c.st.AutoDefault = c.cfg.AutoDefault
		c.saveLog()
		if c.st.Phase == "connected" {
			if c.cfg.AutoDefault {
				c.engage()
			} else {
				c.disengage()
			}
		}
	case "reset":
		if c.rx == nil {
			return
		}
		c.disengage()
		c.stopReceiver()
		if err := c.cfg.Rotate(); err != nil {
			log.Printf("更換 QR code 失敗：%v", err)
		}
		c.saveLog()
		c.st.QR = ""
		c.enter()
	case "copy":
		if c.url != "" {
			c.p.Copy(c.url)
		}
	case "disconnect":
		if c.rx != nil {
			c.rx.Disconnect()
		}
	case "vb":
		c.p.OpenURL(vbURL)
	}
}

func (c *Controller) beginSetup() {
	if c.st.Busy || c.st.Phase != "setup" {
		return
	}
	c.check()
	hadCable := c.st.Cable || c.cab.Disabled
	if !hadCable {
		before, err := c.p.Defaults()
		if err != nil {
			log.Printf("讀取預設裝置失敗：%v", err)
		}
		// 先存檔：安裝中途關掉程式，下次啟動仍能還原。
		c.cfg.PendingRestore = &config.PendingRestore{Defaults: before, BootID: c.p.BootID()}
		c.saveLog()
	}
	c.st.Busy, c.st.Error = true, ""
	go func() {
		r := setupResult{err: c.p.RunElevatedSetup()}
		deadline := time.Now().Add(c.o.pollCable)
		for !hadCable && (r.err == nil || errors.Is(r.err, ErrFirewall)) {
			if cab, err := c.p.Cable(); err == nil && cab.Ready() {
				break
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(c.o.settle / 2)
		}
		c.setup <- r
	}()
}

func (c *Controller) onSetup(r setupResult) {
	c.st.Busy = false
	if r.err != nil {
		log.Printf("準備步驟失敗：%v", r.err)
	}
	if r.err == nil {
		c.cfg.FirewallExe = c.p.ExePath()
		c.saveLog()
	}
	c.check()
	if c.cfg.PendingRestore != nil {
		if c.st.Cable {
			// Windows 會在裝置出現後才晚一點改掉預設值，多還原幾次才保險。
			want := c.cfg.PendingRestore.Defaults
			for range 3 {
				if err := restoreDefaults(c.p, want); err != nil {
					log.Printf("還原預設裝置失敗：%v", err)
				}
				time.Sleep(c.o.settle)
			}
			c.finishRestore()
		} else if r.err == nil || errors.Is(r.err, ErrFirewall) {
			c.st.Phase = "reboot"
			return
		} else {
			c.cfg.PendingRestore = nil // 沒裝成，沒有東西要還原
			c.saveLog()
		}
	}
	c.enter()
	if c.st.Phase != "setup" {
		return
	}
	switch {
	case errors.Is(r.err, ErrDeclined):
		c.st.Error = "剛才按了「否」，所以還沒完成。再按一次「開始準備」，並在 Windows 詢問時按「是」。"
	case errors.Is(r.err, ErrDriver):
		c.st.Error = "虛擬麥克風沒有裝成功。請重新開機後再試，或到 www.vb-cable.com 自行安裝。"
	case errors.Is(r.err, ErrFirewall):
		c.st.Error = "虛擬麥克風裝好了，但防火牆設定失敗。請再按一次「開始準備」。"
	case r.err != nil:
		c.st.Error = "準備步驟沒有完成，請再試一次。"
	case c.st.Error == "":
		c.st.Error = "Windows 沒有套用設定，請再試一次。"
	}
}

func (c *Controller) onPhone(s receiver.State) {
	if !s.Connected {
		if c.st.Phase == "connected" {
			log.Print("手機已離線")
			c.disengage()
			c.stopPlayer()
			c.st.Phase, c.st.Phone, c.st.Muted, c.st.LatencyMs, c.st.Error = "waiting", "", false, 0, ""
			c.refreshLink()
		}
		return
	}
	c.st.Phone, c.st.Muted = s.Phone, s.Muted
	if c.st.Phase == "connected" {
		return
	}
	log.Print("手機已連線")
	c.st.Phase, c.st.Error = "connected", ""
	c.check()
	c.startPlayer()
	if c.cfg.AutoDefault {
		c.engage()
	}
}

func (c *Controller) startPlayer() {
	rx := c.rx
	var out Player
	ready := make(chan struct{})
	out = c.p.Play(func(dst []float32, rate int) {
		s := rx.Read(dst, rate)
		var sum float64
		for _, v := range dst {
			sum += float64(v) * float64(v)
		}
		c.meter.Store(math.Float64bits(math.Sqrt(sum / float64(max(1, len(dst))))))
		select {
		case <-ready:
			c.latency.Store(int64(s.BufferedMS + out.LatencyMS()))
		default:
		}
	}, func(err error) {
		select {
		case <-c.playErr:
		default:
		}
		select {
		case c.playErr <- err:
		default:
		}
	})
	close(ready)
	c.out = out
}

func (c *Controller) stopPlayer() {
	if c.out != nil {
		c.out.Close()
		c.out = nil
	}
	c.latency.Store(0)
	c.meter.Store(0)
}

const playText = "無法把聲音送進 VB-CABLE，正在重試。請確認它在 Windows 音效設定裡沒有被停用。"

func (c *Controller) onPlayback(err error) {
	if c.st.Phase != "connected" {
		return
	}
	if err != nil {
		log.Printf("播放失敗：%v", err)
		c.st.Error = playText
	} else if c.st.Error == playText {
		c.st.Error = ""
	}
}

func (c *Controller) stopReceiver() {
	c.stopPlayer()
	if c.rx != nil {
		c.rx.Close()
		c.rx = nil
	}
	c.st.Phone, c.st.Muted, c.st.LatencyMs = "", false, 0
}

func (c *Controller) engage() {
	if err := engageMic(c.p, c.cfg, c.cab.MicID, c.save); err != nil {
		log.Printf("切換預設麥克風失敗：%v", err)
		c.st.Error = "沒辦法自動切換預設麥克風，請在 App 的設定裡手動選擇。"
	}
}

func (c *Controller) disengage() {
	if err := releaseMic(c.p, c.cfg, c.save); err != nil {
		log.Printf("還原預設麥克風失敗：%v", err)
	}
}

// RestoreMic 供解除安裝使用：只還原麥克風，不啟動其他東西。
func RestoreMic(configPath string, p Platform) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	return releaseMic(p, cfg, func() error { return config.Save(configPath, cfg) })
}
