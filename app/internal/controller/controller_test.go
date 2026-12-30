package controller

import (
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"koudaimic/internal/config"
)

const (
	speaker, headset, mic, usbMic = "喇叭", "耳機", "內建麥克風", "USB 麥克風"
	cableIn, cableOut             = "cable-in", "cable-out"
)

// fakePC 是假的 Windows：只有記憶體裡的裝置與規則，不碰真的系統。
type fakePC struct {
	mu       sync.Mutex
	def      config.Defaults
	cable    Cable
	firewall bool
	boot     string
	sets     int
	setup    func(*fakePC) error
	setups   int
	copied   string
	opened   string
	playing  int
	listed   int
}

func (f *fakePC) Defaults() (config.Defaults, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.def, nil
}

func (f *fakePC) SetDefaultDevice(id string, role int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets++
	if id == speaker || id == headset || id == cableIn {
		f.def.Playback[role] = id
	} else {
		f.def.Recording[role] = id
	}
	return nil
}
func (f *fakePC) IsCable(id string) bool { return strings.HasPrefix(id, "cable") }
func (f *fakePC) Cable() (Cable, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cable, nil
}
func (f *fakePC) FirewallOK(configured string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.firewall && configured == f.ExePath()
}
func (f *fakePC) ExePath() string { return `C:\KoudaiMic.exe` }
func (f *fakePC) BootID() string  { return f.boot }
func (f *fakePC) Interfaces() ([]net.IP, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed++
	return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
}
func (f *fakePC) Hostname() string { return "PC" }
func (f *fakePC) RunElevatedSetup() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setups++
	return f.setup(f)
}
func (f *fakePC) Play(func([]float32, int), func(error)) Player {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.playing++
	return &fakePlayer{f}
}
func (f *fakePC) OpenURL(u string) { f.mu.Lock(); f.opened = u; f.mu.Unlock() }
func (f *fakePC) Copy(s string)    { f.mu.Lock(); f.copied = s; f.mu.Unlock() }

type fakePlayer struct{ f *fakePC }

func (*fakePlayer) LatencyMS() int { return 20 }
func (p *fakePlayer) Close()       { p.f.mu.Lock(); p.f.playing--; p.f.mu.Unlock() }

func roles(a, b, c string) config.Roles { return config.Roles{a, b, c} }

func readyCable() Cable {
	return Cable{RenderID: cableIn, MicID: cableOut, MicName: "CABLE Output (VB-Audio Virtual Cable)"}
}

// install 模擬 VB-CABLE 安裝程式：裝置出現，而且搶走預設喇叭與麥克風。
func install(f *fakePC) error {
	f.cable, f.firewall = readyCable(), true
	f.def = config.Defaults{Playback: roles(cableIn, cableIn, headset), Recording: roles(cableOut, cableOut, cableOut)}
	return nil
}

func newPC() *fakePC {
	return &fakePC{boot: "1", setup: install,
		def: config.Defaults{Playback: roles(speaker, speaker, headset), Recording: roles(mic, mic, usbMic)}}
}

type harness struct {
	t    *testing.T
	c    *Controller
	path string
	mu   sync.Mutex
	st   State
}

func run(t *testing.T, f *fakePC, path string) *harness {
	t.Helper()
	h := &harness{t: t, path: path}
	c, err := Start(Options{ConfigPath: path, Page: "https://example.com/", Bind: net.IPv4(127, 0, 0, 1),
		Render: func(s State) { h.mu.Lock(); h.st = s; h.mu.Unlock() }, Level: func(float64) {},
		pollCable: 100 * time.Millisecond, settle: 10 * time.Millisecond}, f)
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	t.Cleanup(c.Stop)
	return h
}

func (h *harness) wait(what string, ok func(State) bool) State {
	h.t.Helper()
	var s State
	for range 400 {
		h.mu.Lock()
		s = h.st
		h.mu.Unlock()
		if ok(s) {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.QR = ""
	h.t.Fatalf("等不到：%s，目前 %+v", what, s)
	return s
}

func phase(p string) func(State) bool { return func(s State) bool { return s.Phase == p && !s.Busy } }

func TestSetupInstallsAndRestoresDefaults(t *testing.T) {
	f := newPC()
	before := f.def
	path := filepath.Join(t.TempDir(), "config.json")
	h := run(t, f, path)
	h.wait("setup 畫面", phase("setup"))
	f.mu.Lock()
	listed := f.listed
	f.mu.Unlock()
	if listed != 0 { // 開 UDP 之後才會列舉網卡
		t.Fatal("setup 階段不可以先開 UDP")
	}
	h.c.Action("setup", "")
	s := h.wait("waiting 畫面", phase("waiting"))
	if s.QR == "" || s.Error != "" || !s.Cable || !s.Firewall {
		t.Fatalf("狀態不對：error=%q", s.Error)
	}
	if got, _ := f.Defaults(); got != before {
		t.Fatalf("預設裝置沒有還原：%+v", got)
	}
	cfg, _ := config.Load(path)
	if cfg.PendingRestore != nil || cfg.FirewallExe != f.ExePath() {
		t.Fatal("設定檔沒有更新")
	}
}

func TestSetupDeclinedThenRetry(t *testing.T) {
	f := newPC()
	f.setup = func(*fakePC) error { return ErrDeclined }
	h := run(t, f, filepath.Join(t.TempDir(), "c.json"))
	h.wait("setup", phase("setup"))
	h.c.Action("setup", "")
	h.wait("拒絕的說明", func(s State) bool { return !s.Busy && strings.Contains(s.Error, "「否」") })
	f.mu.Lock()
	f.setup = install
	f.mu.Unlock()
	h.c.Action("setup", "")
	h.wait("重試成功", phase("waiting"))
}

func TestSetupErrorsAreExplained(t *testing.T) {
	for want, err := range map[string]error{"沒有裝成功": ErrDriver, "再試一次": errors.New("其他")} {
		f := newPC()
		f.setup = func(*fakePC) error { return err }
		h := run(t, f, filepath.Join(t.TempDir(), "c.json"))
		h.wait("setup", phase("setup"))
		h.c.Action("setup", "")
		h.wait(want, func(s State) bool { return !s.Busy && s.Phase == "setup" && strings.Contains(s.Error, want) })
		h.c.Stop()
	}
	// 驅動裝好但防火牆失敗：留在 setup，而且預設裝置已經還原。
	f := newPC()
	before := f.def
	f.setup = func(f *fakePC) error { _ = install(f); f.firewall = false; return ErrFirewall }
	h := run(t, f, filepath.Join(t.TempDir(), "c.json"))
	h.wait("setup", phase("setup"))
	h.c.Action("setup", "")
	h.wait("防火牆失敗", func(s State) bool { return s.Cable && !s.Firewall && strings.Contains(s.Error, "防火牆") })
	if got, _ := f.Defaults(); got != before {
		t.Fatal("預設裝置沒有還原")
	}
}

func TestRebootThenRestore(t *testing.T) {
	f := newPC()
	before := f.def
	f.setup = func(f *fakePC) error { f.firewall = true; return nil } // 裝好了但裝置還沒出現
	path := filepath.Join(t.TempDir(), "c.json")
	h := run(t, f, path)
	h.wait("setup", phase("setup"))
	h.c.Action("setup", "")
	h.wait("reboot", phase("reboot"))
	h.c.Stop()

	h = run(t, f, path) // 還沒重新開機就再打開
	h.wait("仍要求重開機", phase("reboot"))
	h.c.Stop()

	f.boot = "2"
	_ = install(f)
	h = run(t, f, path)
	h.wait("重新開機後可用", phase("waiting"))
	if got, _ := f.Defaults(); got != before {
		t.Fatalf("重新開機後沒有還原預設裝置：%+v", got)
	}
	h.c.Stop()

	// 重開機後裝置仍然不在：回到 setup，不能卡在 reboot。
	f2 := newPC()
	f2.setup = func(f *fakePC) error { return nil }
	path = filepath.Join(t.TempDir(), "c.json")
	h = run(t, f2, path)
	h.wait("setup", phase("setup"))
	h.c.Action("setup", "")
	h.wait("reboot", phase("reboot"))
	h.c.Stop()
	f2.boot = "2"
	h = run(t, f2, path)
	h.wait("回到 setup", func(s State) bool { return s.Phase == "setup" && s.Error != "" })
}

func TestMovedExeNeedsSetupAgain(t *testing.T) {
	f := newPC()
	_ = install(f)
	path := filepath.Join(t.TempDir(), "c.json")
	cfg, _ := config.Load(path)
	cfg.FirewallExe = `D:\old\KoudaiMic.exe`
	_ = config.Save(path, cfg)
	h := run(t, f, path)
	h.wait("搬過位置要重新準備", func(s State) bool { return s.Phase == "setup" && s.Cable && !s.Firewall })
}

func TestDisabledCableIsExplained(t *testing.T) {
	f := newPC()
	f.cable, f.firewall = Cable{Disabled: true}, true
	h := run(t, f, filepath.Join(t.TempDir(), "c.json"))
	h.wait("停用說明", func(s State) bool { return s.Phase == "setup" && strings.Contains(s.Error, "停用") })
}

func ready(t *testing.T, f *fakePC) *harness {
	t.Helper()
	f.cable, f.firewall = readyCable(), true
	path := filepath.Join(t.TempDir(), "c.json")
	cfg, _ := config.Load(path)
	cfg.FirewallExe = f.ExePath()
	_ = config.Save(path, cfg)
	h := run(t, f, path)
	h.wait("waiting", phase("waiting"))
	return h
}

func TestResetAndSmallActions(t *testing.T) {
	f := newPC()
	h := ready(t, f)
	qr := h.wait("QR", func(s State) bool { return s.QR != "" }).QR
	h.c.Action("copy", "")
	h.c.Action("vb", "")
	h.c.Action("reset", "")
	h.wait("新的 QR", func(s State) bool { return s.QR != "" && s.QR != qr && s.Phase == "waiting" })
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasPrefix(f.copied, "https://example.com/#1.") || f.opened != vbURL {
		t.Fatal("複製或開網頁沒有動作")
	}
}

func save(n *int) func() error { return func() error { *n++; return nil } }

func TestDefaultMicSwitchAndRestore(t *testing.T) {
	f := newPC()
	before := f.def
	cfg, saves := &config.Config{}, 0
	if err := engageMic(f, cfg, cableOut, save(&saves)); err != nil {
		t.Fatal(err)
	}
	if f.def.Recording != roles(cableOut, cableOut, cableOut) || f.def.Playback != before.Playback {
		t.Fatalf("切換結果不對：%+v", f.def)
	}
	if cfg.PrevMic != before.Recording || saves != 1 {
		t.Fatal("三個角色沒有各自記錄")
	}
	if err := releaseMic(f, cfg, save(&saves)); err != nil || f.def != before || cfg.PrevMic != (config.Roles{}) {
		t.Fatalf("還原結果不對：%v %+v", err, f.def)
	}
}

func TestUserChoiceIsNotOverwritten(t *testing.T) {
	f := newPC()
	cfg, n := &config.Config{}, 0
	_ = engageMic(f, cfg, cableOut, save(&n))
	f.def.Recording[1] = usbMic // 使用者中途自己改了一個角色
	_ = releaseMic(f, cfg, save(&n))
	if f.def.Recording != roles(mic, usbMic, usbMic) {
		t.Fatalf("覆蓋了使用者的選擇：%+v", f.def.Recording)
	}

	f = newPC()
	f.def.Recording[0] = cableOut // 本來就選 CABLE 的角色，離線後也要維持
	cfg = &config.Config{}
	_ = engageMic(f, cfg, cableOut, save(&n))
	_ = releaseMic(f, cfg, save(&n))
	if f.def.Recording != roles(cableOut, mic, usbMic) {
		t.Fatalf("%+v", f.def.Recording)
	}
}

func TestSaveFailureDoesNotSwitch(t *testing.T) {
	f := newPC()
	cfg := &config.Config{}
	if engageMic(f, cfg, cableOut, func() error { return errors.New("磁碟滿了") }) == nil || f.sets != 0 {
		t.Fatal("存不了檔就不該切換，否則當掉後還原不了")
	}
}

func TestCrashRecoveryRestoresMic(t *testing.T) {
	f := newPC()
	before := f.def.Recording
	path := filepath.Join(t.TempDir(), "c.json")
	cfg, _ := config.Load(path)
	_ = engageMic(f, cfg, cableOut, func() error { return config.Save(path, cfg) }) // 之後程式當掉
	h := run(t, f, path)
	h.wait("setup", phase("setup"))
	if got, _ := f.Defaults(); got.Recording != before {
		t.Fatalf("下次啟動沒有還原：%+v", got.Recording)
	}
}
