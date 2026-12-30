//go:build windows

// Package platform 是所有 Windows 專屬的程式碼：音訊裝置、WASAPI、提權、防火牆查詢與視窗。
package platform

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 只從 System32 載入，避免「下載」資料夾裡的同名 DLL 被載進來。
var (
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	avrt     = windows.NewLazySystemDLL("avrt.dll")

	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procPropVariantClear = ole32.NewProc("PropVariantClear")
)

type hresult uint32

func (h hresult) Error() string { return fmt.Sprintf("HRESULT 0x%08X", uint32(h)) }

func check(r uintptr) error {
	if int32(r) < 0 {
		return hresult(uint32(r))
	}
	return nil
}

// comObject 是任何 COM 介面指標；call 依 vtable 位置呼叫方法。
type comObject struct{ vtbl *[32]uintptr }

// call 必須有 uintptrescapes：引數多半是區域變數的位址，少了它，Go 搬動堆疊後 COM 會寫到舊位置。
//
//go:uintptrescapes
func (o *comObject) call(index int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.vtbl[index], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return check(r)
}

func (o *comObject) release() {
	if o != nil {
		_, _, _ = syscall.SyscallN(o.vtbl[2], uintptr(unsafe.Pointer(o)))
	}
}

func createInstance(clsid, iid *windows.GUID) (*comObject, error) {
	const clsctxAll = 0x17
	var o *comObject
	r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(clsid)), 0, clsctxAll,
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&o)))
	return o, check(r)
}

// withCOM 在固定的執行緒上、COM 已初始化的狀態下執行 f。
func withCOM(f func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const changedMode = 0x80010106
	err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED)
	if err == nil || err == syscall.Errno(1) { // S_FALSE：這條執行緒已初始化過，仍要配對
		defer windows.CoUninitialize()
	} else if e, ok := err.(syscall.Errno); !ok || uint32(e) != changedMode {
		return err
	}
	return f()
}

func guid(s string) *windows.GUID {
	g, err := windows.GUIDFromString(s)
	if err != nil {
		panic(err)
	}
	return &g
}
