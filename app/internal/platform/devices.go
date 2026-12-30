//go:build windows

package platform

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"koudaimic/internal/config"
	"koudaimic/internal/controller"

	"golang.org/x/sys/windows"
)

const (
	flowRender  = 0
	flowCapture = 1

	deviceActive = 0x1
	deviceAll    = 0xF

	errNotFound = hresult(0x80070490) // 這個角色沒有預設裝置
)

var (
	clsidEnumerator   = guid("{BCDE0395-E52F-467C-8E3D-C4579291692E}")
	iidEnumerator     = guid("{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	clsidPolicyConfig = guid("{870AF99C-171D-4F9E-AF0D-E63DF40C2BC9}")
	iidPolicyConfig   = guid("{F8679F50-850A-41CF-9C72-430F290290C8}")

	pkeyFriendlyName  = propertyKey{*guid("{A45C254E-DF1C-4EFD-8020-67D146A850E0}"), 14}
	pkeyInterfaceName = propertyKey{*guid("{026E516E-B814-414B-83CD-856D6FEF4822}"), 2}
)

type propertyKey struct {
	fmtid windows.GUID
	pid   uint32
}

type propVariant struct {
	vt  uint16
	_   [3]uint16
	ptr *uint16
	_   uintptr
}

// Device 是一個音訊端點。Interface 是驅動裝置的名稱，使用者改端點名稱時不受影響。
type Device struct {
	ID, Name, Interface string
	Active              bool
}

func enumerator() (*comObject, error) { return createInstance(clsidEnumerator, iidEnumerator) }

func listDevices(flow uintptr) ([]Device, error) {
	en, err := enumerator()
	if err != nil {
		return nil, err
	}
	defer en.release()
	var coll *comObject
	if err = en.call(3, flow, deviceAll, uintptr(unsafe.Pointer(&coll))); err != nil {
		return nil, err
	}
	defer coll.release()
	var n uint32
	if err = coll.call(3, uintptr(unsafe.Pointer(&n))); err != nil {
		return nil, err
	}
	var out []Device
	for i := range uintptr(n) {
		var dev *comObject
		if coll.call(4, i, uintptr(unsafe.Pointer(&dev))) != nil {
			continue
		}
		if d, err := describe(dev); err == nil {
			out = append(out, d)
		}
		dev.release()
	}
	return out, nil
}

func describe(dev *comObject) (Device, error) {
	var d Device
	id, err := deviceID(dev)
	if err != nil {
		return d, err
	}
	d.ID = id
	var state uint32
	if err = dev.call(6, uintptr(unsafe.Pointer(&state))); err != nil {
		return d, err
	}
	d.Active = state == deviceActive
	var store *comObject
	if err = dev.call(4, 0, uintptr(unsafe.Pointer(&store))); err != nil {
		return d, err
	}
	defer store.release()
	d.Name = stringProp(store, &pkeyFriendlyName)
	d.Interface = stringProp(store, &pkeyInterfaceName)
	return d, nil
}

func deviceID(dev *comObject) (string, error) {
	var p *uint16
	if err := dev.call(5, uintptr(unsafe.Pointer(&p))); err != nil {
		return "", err
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p), nil
}

func stringProp(store *comObject, key *propertyKey) string {
	const vtLPWSTR = 31
	var v propVariant
	if store.call(5, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&v))) != nil {
		return ""
	}
	defer procPropVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	if v.vt != vtLPWSTR || v.ptr == nil {
		return ""
	}
	return windows.UTF16PtrToString(v.ptr)
}

// ListDevices 列出所有播放與錄音裝置，唯讀。
func ListDevices() (render, capture []Device, err error) {
	err = withCOM(func() (e error) {
		if render, e = listDevices(flowRender); e != nil {
			return e
		}
		capture, e = listDevices(flowCapture)
		return e
	})
	return
}

const cableInterface = "VB-Audio Virtual Cable"

func (d Device) isCable() bool {
	return strings.Contains(d.Interface, cableInterface) || strings.Contains(d.Name, cableInterface)
}

// pickCable 挑出要播進去的裝置與對應的麥克風。
// 新版 VB-CABLE 另有「CABLE In 16ch」，通往同一條虛擬線，CABLE Input 被停用時拿來代替。
func pickCable(render, capture []Device) controller.Cable {
	var c controller.Cable
	best := 0
	for _, d := range render {
		score := 0
		switch {
		case strings.Contains(d.Name, "CABLE Input"):
			score = 3
		case d.isCable() && !strings.Contains(d.Name, "16ch"):
			score = 2 // 名稱被使用者改過
		case d.isCable():
			score = 1
		}
		if score == 0 {
			continue
		}
		if !d.Active {
			c.Disabled = true
		} else if score > best {
			best, c.RenderID = score, d.ID
		}
	}
	best = 0
	for _, d := range capture {
		score := 0
		if strings.Contains(d.Name, "CABLE Output") {
			score = 2
		} else if d.isCable() {
			score = 1
		}
		if score == 0 {
			continue
		}
		if !d.Active {
			c.Disabled = true
		} else if score > best {
			best, c.MicID, c.MicName = score, d.ID, d.Name
		}
	}
	return c
}

func (*Windows) Cable() (controller.Cable, error) {
	r, c, err := ListDevices()
	if err != nil {
		return controller.Cable{}, err
	}
	return pickCable(r, c), nil
}

// FindRender 找名稱含 part 的播放裝置（開發用）。
func FindRender(part string) (string, error) {
	r, _, err := ListDevices()
	if err != nil {
		return "", err
	}
	for _, d := range r {
		if d.Active && strings.Contains(d.Name, part) {
			return d.ID, nil
		}
	}
	return "", fmt.Errorf("找不到播放裝置 %q", part)
}

func (*Windows) Defaults() (config.Defaults, error) {
	var out config.Defaults
	err := withCOM(func() error {
		en, err := enumerator()
		if err != nil {
			return err
		}
		defer en.release()
		for flow, roles := range []*config.Roles{&out.Playback, &out.Recording} {
			for role := range roles {
				var dev *comObject
				err := en.call(4, uintptr(flow), uintptr(role), uintptr(unsafe.Pointer(&dev)))
				if errors.Is(err, errNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				roles[role], err = deviceID(dev)
				dev.release()
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	return out, err
}

func (*Windows) IsCable(id string) bool {
	if id == "" {
		return false
	}
	r, c, err := ListDevices()
	if err != nil {
		return false
	}
	for _, d := range append(r, c...) {
		if d.ID == id {
			return d.isCable()
		}
	}
	return false
}

// SetDefaultDevice 透過未公開但長年穩定的 IPolicyConfig 變更預設裝置。
func (*Windows) SetDefaultDevice(id string, role int) error {
	p, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return err
	}
	return withCOM(func() error {
		pc, err := createInstance(clsidPolicyConfig, iidPolicyConfig)
		if err != nil {
			return err
		}
		defer pc.release()
		const setDefaultEndpoint = 13
		return pc.call(setDefaultEndpoint, uintptr(unsafe.Pointer(p)), uintptr(role))
	})
}
