//go:build windows

package platform

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iidAudioClient   = guid("{1CB9AD4C-DBFA-4C32-B178-C2F568A703B2}")
	iidRenderClient  = guid("{F294ACFC-3146-4483-A7BF-ADDCA7C260E2}")
	iidCaptureClient = guid("{C8ADBD64-E71E-48A0-A4DE-185C395CD317}")
	subtypeFloat     = *guid("{00000003-0000-0010-8000-00AA00389B71}")

	procAvSet    = avrt.NewProc("AvSetMmThreadCharacteristicsW")
	procAvRevert = avrt.NewProc("AvRevertMmThreadCharacteristics")
)

// waveFormat 是 WAVEFORMATEXTENSIBLE。Go 沒有 pack(1)，所以尾端欄位用位元組陣列對齊實際位移。
type waveFormat struct {
	tag            uint16
	channels       uint16
	samplesPerSec  uint32
	avgBytesPerSec uint32
	blockAlign     uint16
	bitsPerSample  uint16
	cbSize         uint16
	validBits      uint16
	channelMask    [4]byte
	subFormat      [16]byte
}

const (
	tagFloat      = 3
	tagExtensible = 0xFFFE

	streamEvent       = 0x00040000
	streamAutoConvert = 0x80000000
	streamSRCQuality  = 0x08000000
	bufferSilent      = 0x2
)

func (f *waveFormat) isFloat32() bool {
	if f.bitsPerSample != 32 {
		return false
	}
	return f.tag == tagFloat ||
		f.tag == tagExtensible && f.cbSize >= 22 && f.subFormat == *(*[16]byte)(unsafe.Pointer(&subtypeFloat))
}

func floatFormat(rate uint32, channels uint16) *waveFormat {
	return &waveFormat{tag: tagFloat, channels: channels, samplesPerSec: rate, bitsPerSample: 32,
		blockAlign: channels * 4, avgBytesPerSec: rate * uint32(channels) * 4}
}

// Player 以 WASAPI shared、event-driven 方式持續播放；裝置失效會自動重開。
type Player struct {
	stop    windows.Handle
	done    chan struct{}
	once    sync.Once
	latency atomic.Int64
}

// Play 立刻回傳，在背景開啟 device() 指定的裝置並用 fill 拉取單聲道聲音。
// 每次開啟成功或失敗都會呼叫 onErr（成功時傳 nil）。
func Play(device func() (string, error), fill func(dst []float32, rate int), onErr func(error)) *Player {
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	p := &Player{stop: stop, done: make(chan struct{})}
	if err != nil {
		close(p.done)
		onErr(err)
		return p
	}
	go func() {
		defer close(p.done)
		for {
			err := withCOM(func() error {
				id, err := device()
				if err != nil {
					return err
				}
				return p.session(id, fill, func() { onErr(nil) })
			})
			if err == nil {
				return
			}
			p.latency.Store(0)
			onErr(err)
			if s, _ := windows.WaitForSingleObject(p.stop, 1000); s == windows.WAIT_OBJECT_0 {
				return
			}
		}
	}()
	return p
}

// LatencyMS 是已交給 Windows、還沒播出的長度。
func (p *Player) LatencyMS() int { return int(p.latency.Load()) }

func (p *Player) Close() {
	p.once.Do(func() {
		if p.stop != 0 {
			_ = windows.SetEvent(p.stop)
		}
		<-p.done
		if p.stop != 0 {
			_ = windows.CloseHandle(p.stop)
		}
	})
}

// openClient 啟用裝置的 IAudioClient 並初始化成 float32；優先用裝置的 mix format，
// 取樣率與聲道自己轉。極少數非 float 的裝置才交給 Windows 轉換。
func openClient(id string, extraFlags uintptr, duration time.Duration) (*comObject, *waveFormat, error) {
	en, err := enumerator()
	if err != nil {
		return nil, nil, err
	}
	defer en.release()
	wid, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return nil, nil, err
	}
	var dev *comObject
	if err = en.call(5, uintptr(unsafe.Pointer(wid)), uintptr(unsafe.Pointer(&dev))); err != nil {
		return nil, nil, fmt.Errorf("開啟裝置：%w", err)
	}
	defer dev.release()
	var client *comObject
	if err = dev.call(3, uintptr(unsafe.Pointer(iidAudioClient)), 0x17, 0, uintptr(unsafe.Pointer(&client))); err != nil {
		return nil, nil, fmt.Errorf("啟用裝置：%w", err)
	}
	var mix *waveFormat
	if err = client.call(8, uintptr(unsafe.Pointer(&mix))); err != nil {
		client.release()
		return nil, nil, fmt.Errorf("讀取格式：%w", err)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(mix))
	flags, use := extraFlags, mix
	if !mix.isFloat32() {
		use = floatFormat(48000, 2)
		flags |= streamAutoConvert | streamSRCQuality
	}
	if err = client.call(3, 0, flags, uintptr(duration/100), 0, uintptr(unsafe.Pointer(use)), 0); err != nil {
		client.release()
		return nil, nil, fmt.Errorf("初始化：%w", err)
	}
	return client, floatFormat(use.samplesPerSec, use.channels), nil
}

// session 播放到收到 stop（回傳 nil）或裝置出錯為止。
func (p *Player) session(id string, fill func([]float32, int), opened func()) error {
	client, f, err := openClient(id, streamEvent, 20*time.Millisecond)
	if err != nil {
		return err
	}
	defer client.release()
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	if err = client.call(13, uintptr(event)); err != nil {
		return err
	}
	var size uint32
	if err = client.call(4, uintptr(unsafe.Pointer(&size))); err != nil {
		return err
	}
	var render *comObject
	if err = client.call(14, uintptr(unsafe.Pointer(iidRenderClient)), uintptr(unsafe.Pointer(&render))); err != nil {
		return err
	}
	defer render.release()

	name, _ := windows.UTF16PtrFromString("Pro Audio")
	var task uint32
	if h, _, _ := procAvSet.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&task))); h != 0 {
		defer procAvRevert.Call(h)
	}

	rate, channels := int(f.samplesPerSec), int(f.channels)
	mono := make([]float32, size)
	write := func(silent bool) error {
		var padding uint32
		if err := client.call(6, uintptr(unsafe.Pointer(&padding))); err != nil {
			return err
		}
		n := size - padding
		p.latency.Store(int64(size) * 1000 / int64(rate))
		if n == 0 {
			return nil
		}
		var data *float32
		if err := render.call(3, uintptr(n), uintptr(unsafe.Pointer(&data))); err != nil {
			return err
		}
		if silent {
			return render.call(4, uintptr(n), bufferSilent)
		}
		fill(mono[:n], rate)
		spread(unsafe.Slice(data, int(n)*channels), mono[:n], channels)
		return render.call(4, uintptr(n), 0)
	}
	if err = write(true); err != nil {
		return err
	}
	if err = client.call(10); err != nil {
		return err
	}
	defer client.call(11)
	opened()
	for {
		s, err := windows.WaitForMultipleObjects([]windows.Handle{p.stop, event}, false, 2000)
		switch {
		case err != nil && s != uint32(windows.WAIT_TIMEOUT):
			return err
		case s == windows.WAIT_OBJECT_0:
			return nil
		case s == uint32(windows.WAIT_TIMEOUT):
			return errors.New("音效裝置沒有回應")
		}
		if err = write(false); err != nil {
			return err
		}
	}
}

// spread 把單聲道放進左右聲道；多聲道裝置的其餘聲道保持靜音。
func spread(dst, mono []float32, channels int) {
	clear(dst)
	for i, v := range mono {
		for c := range min(channels, 2) {
			dst[i*channels+c] = v
		}
	}
}

// Record 從錄音裝置收一段單聲道聲音（開發驗證用）。
func Record(id string, d time.Duration) (samples []float32, rate int, err error) {
	err = withCOM(func() error {
		client, f, err := openClient(id, 0, 200*time.Millisecond)
		if err != nil {
			return err
		}
		defer client.release()
		var capture *comObject
		if err = client.call(14, uintptr(unsafe.Pointer(iidCaptureClient)), uintptr(unsafe.Pointer(&capture))); err != nil {
			return err
		}
		defer capture.release()
		if err = client.call(10); err != nil {
			return err
		}
		defer client.call(11)
		rate = int(f.samplesPerSec)
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			for {
				var n, flags uint32
				if err = capture.call(5, uintptr(unsafe.Pointer(&n))); err != nil {
					return err
				}
				if n == 0 {
					break
				}
				var data *float32
				if err = capture.call(3, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&n)),
					uintptr(unsafe.Pointer(&flags)), 0, 0); err != nil {
					return err
				}
				for i, v := range unsafe.Slice(data, int(n)*int(f.channels)) {
					if i%int(f.channels) == 0 {
						if flags&bufferSilent != 0 || math.IsNaN(float64(v)) {
							v = 0
						}
						samples = append(samples, v)
					}
				}
				if err = capture.call(4, uintptr(n)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return
}
