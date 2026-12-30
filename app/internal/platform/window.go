//go:build windows

package platform

import (
	"encoding/json"
	"errors"
	"log"
	"runtime"
	"sync"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	windowClass = "KoudaiMicWindow"
	mutexName   = `Local\KoudaiMic`
	iconID      = 1

	wmDestroy    = 0x0002
	wmMove       = 0x0003
	wmSize       = 0x0005
	wmActivate   = 0x0006
	wmClose      = 0x0010
	wmEndSession = 0x0016
	wmTimer      = 0x0113
	wmDPIChanged = 0x02E0
	wmDispatch   = 0x8000 + 1

	windowStyle = 0x00CA0000 // 標題列、系統選單、最小化；不可縮放也沒有最大化
)

var (
	procRegisterClass       = user32.NewProc("RegisterClassExW")
	procCreateWindow        = user32.NewProc("CreateWindowExW")
	procDefWindowProc       = user32.NewProc("DefWindowProcW")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procGetMessage          = user32.NewProc("GetMessageW")
	procTranslateMessage    = user32.NewProc("TranslateMessage")
	procDispatchMessage     = user32.NewProc("DispatchMessageW")
	procPostMessage         = user32.NewProc("PostMessageW")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForeground       = user32.NewProc("SetForegroundWindow")
	procSetWindowPos        = user32.NewProc("SetWindowPos")
	procFindWindow          = user32.NewProc("FindWindowW")
	procIsIconic            = user32.NewProc("IsIconic")
	procLoadImage           = user32.NewProc("LoadImageW")
	procLoadCursor          = user32.NewProc("LoadCursorW")
	procSetTimer            = user32.NewProc("SetTimer")
	procKillTimer           = user32.NewProc("KillTimer")
	procGetDpiForWindow     = user32.NewProc("GetDpiForWindow")
	procAdjustRectForDpi    = user32.NewProc("AdjustWindowRectExForDpi")
	procMonitorFromWindow   = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo      = user32.NewProc("GetMonitorInfoW")
	procCreateSolidBrush    = gdi32.NewProc("CreateSolidBrush")
	dwmapi                  = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttribe = dwmapi.NewProc("DwmSetWindowAttribute")
)

type rect struct{ left, top, right, bottom int32 }

type message struct {
	hwnd    windows.HWND
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	x, y    int32
	private uint32
}

type wndClass struct {
	size, style         uint32
	proc                uintptr
	clsExtra, wndExtra  int32
	instance, icon      windows.Handle
	cursor, background  windows.Handle
	menuName, className *uint16
	iconSmall           windows.Handle
}

type WindowOptions struct {
	Title, HTML, DataPath string
	Width, Height         int  // 內容區大小，以 96 DPI 為準
	Extra                 bool // 開發用展示視窗，不參與單一執行個體
	OnAction              func(name, value string)
	OnEndSession          func() // Windows 登出或關機時同步呼叫
}

// Window 是承載 WebView2 的固定大小視窗。除了 Dispatch、Call 與 Handle，
// 其餘方法都只能在建立它的執行緒上使用。
type Window struct {
	o       WindowOptions
	hwnd    windows.HWND
	browser *edge.Chromium
	ready   bool // WebView2 已建好
	shown   bool

	mu    sync.Mutex
	queue []func()
}

var current *Window // 視窗訊息回呼用；整個程式只有一個視窗

func ptr(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		p, _ = windows.UTF16PtrFromString("")
	}
	return p
}

// AcquireSingleInstance 回傳 false 代表已經有一個在執行；它的視窗會被叫到前面。
func AcquireSingleInstance() bool {
	_, err := windows.CreateMutex(nil, false, ptr(mutexName)) // 刻意不關閉，程式結束時由系統釋放
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return true
	}
	if h, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(ptr(windowClass))), 0); h != 0 {
		bringToFront(windows.HWND(h))
	}
	return false
}

func bringToFront(h windows.HWND) {
	const restore, show = 9, 5
	cmd := uintptr(show)
	if r, _, _ := procIsIconic.Call(uintptr(h)); r != 0 {
		cmd = restore
	}
	_, _, _ = procShowWindow.Call(uintptr(h), cmd)
	_, _, _ = procSetForeground.Call(uintptr(h))
}

func darkMode() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

// NewWindow 建立視窗與 WebView2；內容載入完才顯示，避免先閃一片白。
func NewWindow(o WindowOptions) (*Window, error) {
	runtime.LockOSThread()
	w := &Window{o: o}
	current = w
	var module windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &module)
	class := windowClass
	if o.Extra {
		class += "Demo"
	}
	dark := darkMode()
	background := uintptr(0xEAF1F3) // BGR，與 ui/index.html 的 --bg 相同
	if dark {
		background = 0x181A17
	}
	brush, _, _ := procCreateSolidBrush.Call(background)
	cursor, _, _ := procLoadCursor.Call(0, 32512)
	icon := func(size uintptr) windows.Handle {
		h, _, _ := procLoadImage.Call(uintptr(module), iconID, 1, size, size, 0)
		return windows.Handle(h)
	}
	wc := wndClass{proc: windows.NewCallback(windowProc), instance: module, className: ptr(class),
		icon: icon(64), iconSmall: icon(32), cursor: windows.Handle(cursor), background: windows.Handle(brush)}
	wc.size = uint32(unsafe.Sizeof(wc))
	if r, _, err := procRegisterClass.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return nil, err
	}
	const useDefault = 0x80000000
	h, _, err := procCreateWindow.Call(0, uintptr(unsafe.Pointer(ptr(class))), uintptr(unsafe.Pointer(ptr(o.Title))),
		windowStyle, useDefault, useDefault, uintptr(o.Width), uintptr(o.Height), 0, 0, uintptr(module), 0)
	if h == 0 {
		return nil, err
	}
	w.hwnd = windows.HWND(h)
	if dark {
		on := uint32(1)
		const immersiveDarkMode = 20
		_, _, _ = procDwmSetWindowAttribe.Call(h, immersiveDarkMode, uintptr(unsafe.Pointer(&on)), 4)
	}
	w.place()

	b := edge.NewChromium()
	b.DataPath = o.DataPath
	b.MessageCallback = func(s string) {
		var a [2]string
		if json.Unmarshal([]byte(s), &a) == nil {
			o.OnAction(a[0], a[1])
		}
	}
	b.NavigationCompletedCallback = func(*edge.ICoreWebView2, *edge.ICoreWebView2NavigationCompletedEventArgs) { w.show() }
	w.browser = b
	if !b.Embed(h) {
		return nil, errors.New("WebView2 無法啟動")
	}
	w.ready = true
	if s, err := b.GetSettings(); err == nil {
		_ = s.PutAreDefaultContextMenusEnabled(false)
		_ = s.PutAreDevToolsEnabled(false)
		_ = s.PutIsZoomControlEnabled(false)
		_ = s.PutIsStatusBarEnabled(false)
		_ = s.PutAreBrowserAcceleratorKeysEnabled(false)
	}
	b.Init(`window.goAction=(n,v)=>window.chrome.webview.postMessage(JSON.stringify([n,v]));
for(const e of ['dragover','drop'])window.addEventListener(e,x=>x.preventDefault());`)
	b.Resize()
	b.NavigateToString(o.HTML)
	_, _, _ = procSetTimer.Call(h, 1, 5000, 0) // 萬一載入事件沒來，也不要讓視窗永遠隱藏
	return w, nil
}

// place 依所在螢幕的 DPI 算出外框大小並置中。
func (w *Window) place() {
	dpi, _, _ := procGetDpiForWindow.Call(uintptr(w.hwnd))
	if dpi == 0 {
		dpi = 96
	}
	r := rect{0, 0, int32(w.o.Width) * int32(dpi) / 96, int32(w.o.Height) * int32(dpi) / 96}
	_, _, _ = procAdjustRectForDpi.Call(uintptr(unsafe.Pointer(&r)), windowStyle, 0, 0, dpi)
	width, height := r.right-r.left, r.bottom-r.top
	info := struct {
		size          uint32
		monitor, work rect
		flags         uint32
	}{}
	info.size = uint32(unsafe.Sizeof(info))
	const nearest = 2
	mon, _, _ := procMonitorFromWindow.Call(uintptr(w.hwnd), nearest)
	_, _, _ = procGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&info)))
	x := info.work.left + (info.work.right-info.work.left-width)/2
	y := max(info.work.top, info.work.top+(info.work.bottom-info.work.top-height)/2)
	const noZOrder, noActivate = 4, 16
	_, _, _ = procSetWindowPos.Call(uintptr(w.hwnd), 0, uintptr(x), uintptr(y), uintptr(width), uintptr(height), noZOrder|noActivate)
}

func (w *Window) show() {
	if w.shown {
		return
	}
	w.shown = true
	_, _, _ = procKillTimer.Call(uintptr(w.hwnd), 1)
	bringToFront(w.hwnd)
	_ = w.browser.Show() // 在隱藏的視窗裡建立的 WebView2 預設不可見，不叫它就是一片空白
	w.browser.Resize()
	w.browser.Focus()
}

func (w *Window) Handle() windows.HWND { return w.hwnd }

// Dispatch 把 f 排到視窗執行緒執行。
func (w *Window) Dispatch(f func()) {
	w.mu.Lock()
	w.queue = append(w.queue, f)
	w.mu.Unlock()
	_, _, _ = procPostMessage.Call(uintptr(w.hwnd), wmDispatch, 0, 0)
}

// Call 呼叫頁面上的全域函式；參數一律經 json.Marshal，不會被當成程式碼。
func (w *Window) Call(name string, arg any) {
	b, err := json.Marshal(arg)
	if err != nil {
		log.Printf("狀態無法轉成 JSON：%v", err)
		return
	}
	w.Dispatch(func() { w.browser.Eval("window." + name + "&&window." + name + "(" + string(b) + ")") })
}

// Run 處理視窗訊息，直到視窗關閉。
func (w *Window) Run() {
	var m message
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func windowProc(hwnd windows.HWND, msg uint32, wp, lp uintptr) uintptr {
	w := current
	if w != nil && w.hwnd == hwnd {
		switch msg {
		case wmDispatch:
			w.mu.Lock()
			q := w.queue
			w.queue = nil
			w.mu.Unlock()
			if w.ready {
				for _, f := range q {
					f()
				}
			}
			return 0
		case wmSize:
			const minimized = 1
			switch {
			case !w.ready || !w.shown:
			case wp == minimized:
				_ = w.browser.Hide()
			default:
				_ = w.browser.Show()
				w.browser.Resize()
			}
		case wmMove:
			if w.ready {
				_ = w.browser.NotifyParentWindowPositionChanged()
			}
		case wmActivate:
			if w.ready && w.shown && wp&0xFFFF != 0 {
				w.browser.Focus()
			}
		case wmTimer:
			w.show()
			return 0
		case wmDPIChanged:
			r := *(**rect)(unsafe.Pointer(&lp))
			const noZOrder, noActivate = 4, 16
			_, _, _ = procSetWindowPos.Call(uintptr(hwnd), 0, uintptr(r.left), uintptr(r.top),
				uintptr(r.right-r.left), uintptr(r.bottom-r.top), noZOrder|noActivate)
			return 0
		case wmEndSession:
			if wp != 0 && w.o.OnEndSession != nil {
				w.o.OnEndSession()
			}
			return 0
		case wmClose:
			_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}
	r, _, _ := procDefWindowProc.Call(uintptr(hwnd), uintptr(msg), wp, lp)
	return r
}

// Ask 顯示是／否訊息框，Tell 只有確定。
func Ask(text string) bool {
	const yesNo, warning, idYes = 0x4, 0x30, 6
	r, _ := windows.MessageBox(0, ptr(text), ptr("口袋麥"), yesNo|warning)
	return r == idYes
}

func Tell(text string) {
	const information = 0x40
	_, _ = windows.MessageBox(0, ptr(text), ptr("口袋麥"), information)
}
