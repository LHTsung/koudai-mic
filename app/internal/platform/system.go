//go:build windows

package platform

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"koudaimic/internal/controller"
	"koudaimic/internal/link"
	"koudaimic/internal/setup"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	SetupFlag     = "--elevated-setup"
	UninstallFlag = "--elevated-uninstall"
)

// Windows 是 controller.Platform 與 setup.System 的真實作。
type Windows struct {
	Window func() windows.HWND // 讓 UAC 與剪貼簿知道是哪個視窗要求的
}

var (
	_ controller.Platform = (*Windows)(nil)
	_ setup.System        = (*Windows)(nil)
)

func (w *Windows) hwnd() windows.HWND {
	if w.Window == nil {
		return 0
	}
	return w.Window()
}

func (*Windows) ExePath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}

func (*Windows) Interfaces() ([]net.IP, error) { return link.Interfaces() }

func (*Windows) Hostname() string {
	name, _ := os.Hostname()
	return name
}

// BootID 每次開機都會加一，用來分辨使用者重新開機了沒。
func (*Windows) BootID() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management\PrefetchParameters`, registry.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		if v, _, err := k.GetIntegerValue("BootId"); err == nil {
			return fmt.Sprint(v)
		}
	}
	// 讀不到時退回用開機時刻，以十分鐘為單位避開校時誤差。
	return time.Now().Add(-windows.DurationSinceBoot()).Round(10 * time.Minute).UTC().Format(time.RFC3339)
}

const firewallKey = `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy\FirewallRules`

func firewallRules() ([]string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, firewallKey, registry.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	names, err := k.ReadValueNames(0)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range names {
		if v, _, err := k.GetStringValue(n); err == nil {
			out = append(out, v)
		}
	}
	return out, nil
}

// ruleMatches 判斷一條登錄檔格式的規則是不是我們替 exe 加的那條。
func ruleMatches(rule, exe string) bool {
	f := map[string]string{}
	for _, part := range strings.Split(rule, "|") {
		if k, v, ok := strings.Cut(part, "="); ok {
			f[k] = v
		}
	}
	app := f["App"]
	if s, err := registry.ExpandString(app); err == nil {
		app = s
	}
	return f["Name"] == setup.RuleName && f["Active"] == "TRUE" && f["Action"] == "Allow" && f["Dir"] == "In" &&
		strings.EqualFold(app, exe)
}

func (w *Windows) FirewallOK(configured string) bool {
	exe := w.ExePath()
	if exe == "" || !strings.EqualFold(configured, exe) {
		return false
	}
	rules, err := firewallRules()
	if err != nil {
		log.Printf("讀不到防火牆規則，以設定檔為準：%v", err)
		return true
	}
	for _, r := range rules {
		if ruleMatches(r, exe) {
			return true
		}
	}
	return false
}

type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	hwnd       windows.HWND
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    uintptr
	idList     uintptr
	class      *uint16
	keyClass   uintptr
	hotKey     uint32
	icon       uintptr
	process    windows.Handle
}

var procShellExecuteEx = shell32.NewProc("ShellExecuteExW")

// runElevated 以系統管理員身分重新執行自己，等它結束並回傳結束代碼。
func (w *Windows) runElevated(arg string) (uint32, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE) == nil {
		defer windows.CoUninitialize()
	}
	utf16 := func(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }
	const noCloseProcess, noAsync = 0x40, 0x100
	info := shellExecuteInfo{mask: noCloseProcess | noAsync, hwnd: w.hwnd(), verb: utf16("runas"),
		file: utf16(w.ExePath()), parameters: utf16(arg), show: windows.SW_HIDE}
	info.size = uint32(unsafe.Sizeof(info))
	if r, _, err := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return 0, controller.ErrDeclined
		}
		return 0, err
	}
	if info.process == 0 {
		return 0, errors.New("沒有取得提權程序")
	}
	defer windows.CloseHandle(info.process)
	if s, err := windows.WaitForSingleObject(info.process, uint32((10 * time.Minute).Milliseconds())); err != nil {
		return 0, err
	} else if s != windows.WAIT_OBJECT_0 {
		return 0, errors.New("準備步驟逾時")
	}
	var code uint32
	err := windows.GetExitCodeProcess(info.process, &code)
	return code, err
}

func (w *Windows) RunElevatedSetup() error {
	code, err := w.runElevated(SetupFlag)
	if err != nil {
		return err
	}
	switch code {
	case setup.ExitOK:
		return nil
	case setup.ExitDriver:
		return controller.ErrDriver
	case setup.ExitFirewall:
		return controller.ErrFirewall
	}
	return fmt.Errorf("提權程序結束代碼 %d", code)
}

func (w *Windows) RunElevatedUninstall() error {
	code, err := w.runElevated(UninstallFlag)
	if err == nil && code != 0 {
		err = fmt.Errorf("提權程序結束代碼 %d", code)
	}
	return err
}

// HasFirewallRule 檢查是否還有任何同名規則。
func HasFirewallRule() bool {
	rules, _ := firewallRules()
	for _, r := range rules {
		if strings.Contains(r, "|Name="+setup.RuleName+"|") {
			return true
		}
	}
	return false
}

func (*Windows) CableInstalled() bool {
	r, c, err := ListDevices()
	if err != nil {
		return false
	}
	for _, d := range append(r, c...) {
		if d.isCable() {
			return true
		}
	}
	return false
}

// 只有系統管理員與系統本身有權限，也不繼承上層的權限。
const secureSDDL = "O:BAG:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)"

// SecureTempDir 在建立的當下就套用權限，中間沒有空檔讓一般權限的程式把檔案換掉。
func (*Windows) SecureTempDir() (string, error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", err
	}
	return secureDir(base, secureSDDL)
}

func secureDir(base, sddl string) (string, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return "", err
	}
	id, err := windows.GenerateGUID()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "KoudaiMic-"+strings.Trim(id.String(), "{}"))
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return dir, windows.CreateDirectory(p, sa) // 已存在就會失敗，不會沿用別人的目錄
}

func (*Windows) Netsh() string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		dir = `C:\Windows\System32`
	}
	return filepath.Join(dir, "netsh.exe")
}

func (*Windows) Run(exe, cmdline, dir string) error {
	cmd := exec.Command(exe)
	cmd.Dir = dir
	// netsh 的 key="value" 寫法和 Go 預設的引號規則不同，所以自己組命令列。
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + exe + `" ` + cmdline, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return err
	}
	t := time.AfterFunc(5*time.Minute, func() { _ = cmd.Process.Kill() })
	defer t.Stop()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%s：%w", filepath.Base(exe), err)
	}
	return nil
}

func (*Windows) Logf(format string, args ...any) { log.Printf(format, args...) }

func (w *Windows) Play(fill func([]float32, int), onErr func(error)) controller.Player {
	return Play(func() (string, error) {
		c, err := w.Cable()
		if err == nil && c.RenderID == "" {
			err = errors.New("找不到 CABLE Input")
		}
		return c.RenderID, err
	}, fill, onErr)
}

func (*Windows) OpenURL(url string) {
	verb, _ := windows.UTF16PtrFromString("open")
	u, err := windows.UTF16PtrFromString(url)
	if err != nil {
		return
	}
	if err = windows.ShellExecute(0, verb, u, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		log.Printf("開啟網頁失敗：%v", err)
	}
}

var (
	procOpenClipboard      = user32.NewProc("OpenClipboard")
	procCloseClipboard     = user32.NewProc("CloseClipboard")
	procEmptyClipboard     = user32.NewProc("EmptyClipboard")
	procSetClipboardData   = user32.NewProc("SetClipboardData")
	procRegisterClipFormat = user32.NewProc("RegisterClipboardFormatW")
	procGlobalAlloc        = kernel32.NewProc("GlobalAlloc")
	procGlobalLock         = kernel32.NewProc("GlobalLock")
	procGlobalUnlock       = kernel32.NewProc("GlobalUnlock")
	procRtlMoveMemory      = kernel32.NewProc("RtlMoveMemory")
)

func (w *Windows) Copy(text string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	data, err := windows.UTF16FromString(text)
	if err != nil {
		return
	}
	for try := 0; ; try++ {
		if r, _, _ := procOpenClipboard.Call(uintptr(w.hwnd())); r != 0 {
			break
		}
		if try == 10 {
			log.Print("剪貼簿正被其他程式使用")
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer procCloseClipboard.Call()
	_, _, _ = procEmptyClipboard.Call()
	set := func(format uintptr, b []uint16) {
		const moveable = 2
		size := uintptr(len(b) * 2)
		h, _, _ := procGlobalAlloc.Call(moveable, size)
		if h == 0 {
			return
		}
		p, _, _ := procGlobalLock.Call(h)
		_, _, _ = procRtlMoveMemory.Call(p, uintptr(unsafe.Pointer(&b[0])), size)
		_, _, _ = procGlobalUnlock.Call(h)
		_, _, _ = procSetClipboardData.Call(format, h)
	}
	const unicodeText = 13
	set(unicodeText, data)
	// 連結等同密碼，請 Windows 不要留在剪貼簿歷程記錄或同步到雲端。
	name, _ := windows.UTF16PtrFromString("ExcludeClipboardContentFromMonitorProcessing")
	if f, _, _ := procRegisterClipFormat.Call(uintptr(unsafe.Pointer(name))); f != 0 {
		set(f, []uint16{0, 0})
	}
}

// WebView2Installed 依微軟文件的方式查登錄檔。
func WebView2Installed() bool {
	const id = `Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	for _, c := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\` + id},
		{registry.LOCAL_MACHINE, `SOFTWARE\` + id},
		{registry.CURRENT_USER, `Software\` + id},
	} {
		k, err := registry.OpenKey(c.root, c.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, err := k.GetStringValue("pv")
		k.Close()
		if err == nil && v != "" && v != "0.0.0.0" {
			return true
		}
	}
	return false
}

// DataDir 是設定、log 與 WebView2 資料的位置。
func DataDir() (string, error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	return filepath.Join(base, "KoudaiMic"), err
}
