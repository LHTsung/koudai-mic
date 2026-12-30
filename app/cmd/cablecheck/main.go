//go:build windows

// cablecheck 是開發用檢查：列出音訊裝置（唯讀），或從 CABLE Output 錄一段存成 WAV。
// 不會變更任何系統設定。
package main

import (
	"flag"
	"fmt"
	"log"
	"time"

	"koudaimic/internal/audio"
	"koudaimic/internal/platform"
)

func main() {
	wav := flag.String("record", "", "從 CABLE Output 錄音並存到這個 WAV")
	d := flag.Duration("duration", 5*time.Second, "錄多久")
	flag.Parse()

	w := &platform.Windows{}
	cable, err := w.Cable()
	if err != nil {
		log.Fatal(err)
	}
	if *wav != "" {
		if cable.MicID == "" {
			log.Fatal("找不到 CABLE Output")
		}
		samples, rate, err := platform.Record(cable.MicID, *d)
		if err != nil {
			log.Fatal(err)
		}
		f, err := audio.NewWAV(*wav)
		if err != nil {
			log.Fatal(err)
		}
		if err = f.Write(samples); err != nil {
			log.Fatal(err)
		}
		if err = f.Close(); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("rate=%d samples=%d\n", rate, len(samples))
		return
	}

	render, capture, err := platform.ListDevices()
	if err != nil {
		log.Fatal(err)
	}
	def, err := w.Defaults()
	if err != nil {
		log.Fatal(err)
	}
	show := func(title string, list []platform.Device, roles [3]string) {
		fmt.Println(title)
		for _, d := range list {
			if !d.Active {
				continue
			}
			mark := ""
			for i, r := range []string{"預設", "多媒體", "通訊"} {
				if roles[i] == d.ID {
					mark += " [" + r + "]"
				}
			}
			fmt.Printf("  %s%s\n", d.Name, mark)
		}
	}
	show("播放", render, def.Playback)
	show("錄音", capture, def.Recording)
	fmt.Printf("VB-CABLE 可用=%t 有停用的端點=%t 麥克風=%q\n", cable.Ready(), cable.Disabled, cable.MicName)
	for _, d := range render {
		if d.ID == cable.RenderID {
			fmt.Printf("聲音會播進 %q\n", d.Name)
		}
	}
}
