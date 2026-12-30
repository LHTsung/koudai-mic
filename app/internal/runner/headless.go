// Package runner 是沒有視窗的測試用流程：印出連結，把收到的聲音寫成 WAV。
package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"time"

	"koudaimic/internal/audio"
	"koudaimic/internal/config"
	"koudaimic/internal/link"
	"koudaimic/internal/receiver"
)

type Options struct {
	Config, Page, WAV, LinkFile string
	IP                          string // 只用這個位址；是 loopback 時也只綁 loopback，不會驚動防火牆
	Output                      string // 改播到名稱含這段文字的播放裝置（只有 Windows）
	Volume                      float64
	Duration                    time.Duration
}

func Headless(ctx context.Context, o Options) error {
	c, err := config.Load(o.Config)
	if err != nil {
		return err
	}
	bind := net.IPv4zero
	var ips []net.IP
	if o.IP != "" {
		ip := net.ParseIP(o.IP).To4()
		if ip == nil {
			return errors.New("--ip 不是有效的 IPv4")
		}
		ips = []net.IP{ip}
		if ip.IsLoopback() {
			bind = ip
		}
	} else if ips, err = link.Interfaces(); err != nil {
		return err
	}
	r, err := receiver.Listen(c, bind)
	if err != nil {
		return err
	}
	defer r.Close()
	if err = config.Save(o.Config, c); err != nil {
		return err
	}
	name, _ := os.Hostname()
	url := link.URL(o.Page, c, ips, name)
	// 連結等同密碼，只交給執行這個指令的人，不進 log。
	if o.LinkFile != "" {
		if err = os.MkdirAll(filepath.Dir(o.LinkFile), 0o700); err != nil {
			return err
		}
		if err = os.WriteFile(o.LinkFile, []byte(url), 0o600); err != nil {
			return err
		}
	} else {
		fmt.Println(url)
	}
	if o.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.Duration)
		defer cancel()
	}

	var stats audio.Stats
	defer func() { fmt.Printf("stats %+v\n", stats) }()
	if o.Output != "" {
		stop, err := play(o.Output, func(dst []float32, rate int) {
			if s := r.Read(dst, rate); s.Ratio != 0 {
				stats = s
			}
			for i := range dst {
				dst[i] *= float32(o.Volume)
			}
		})
		if err != nil {
			return err
		}
		defer stop()
		for {
			select {
			case s := <-r.Events():
				report(s)
			case <-ctx.Done():
				return nil
			}
		}
	}

	w, err := audio.NewWAV(o.WAV)
	if err != nil {
		return err
	}
	defer w.Close()
	// 依實際經過的時間取樣，計時器誤差才不會被當成時鐘漂移。
	const chunk = 480
	buf := make([]float32, chunk)
	start, written := time.Now(), 0
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			due := int(math.Floor(time.Since(start).Seconds() * 48000))
			for ; written+chunk <= due; written += chunk {
				if s := r.Read(buf, 48000); s.Ratio != 0 {
					stats = s
				}
				if err = w.Write(buf); err != nil {
					return err
				}
			}
		case s := <-r.Events():
			report(s)
		case <-ctx.Done():
			return nil
		}
	}
}

func report(s receiver.State) {
	fmt.Printf("connected=%t phone=%s muted=%t\n", s.Connected, s.Phone, s.Muted)
}
