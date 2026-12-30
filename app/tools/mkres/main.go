// mkres 產生 exe 的圖示、manifest 與版本資訊（.syso）。圖示是程式畫的：深色圓加麥克風。
// 只有要改圖示或版本時才需要重跑：.\tools\mkres.ps1
package main

import (
	"flag"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
)

func main() {
	out := flag.String("out", "rsrc_windows_amd64.syso", "輸出的 .syso")
	preview := flag.String("preview", "", "另外輸出 PNG 供檢查")
	ver := flag.String("version", "1.0.0.0", "版本")
	flag.Parse()

	var images []image.Image
	for _, s := range []int{256, 64, 48, 40, 32, 24, 20, 16} {
		images = append(images, draw(s))
	}
	icon, err := winres.NewIconFromImages(images)
	check(err)
	rs := &winres.ResourceSet{}
	check(rs.SetIcon(winres.ID(1), icon))
	rs.SetManifest(winres.AppManifest{
		Identity:            winres.AssemblyIdentity{Name: "KoudaiMic"},
		Description:         "口袋麥",
		ExecutionLevel:      winres.AsInvoker,
		DPIAwareness:        winres.DPIPerMonitorV2,
		UseCommonControlsV6: true,
		LongPathAware:       true,
	})
	vi := version.Info{}
	vi.SetFileVersion(*ver)
	vi.SetProductVersion(*ver)
	for k, v := range map[string]string{
		version.ProductName: "口袋麥", version.FileDescription: "口袋麥", version.InternalName: "KoudaiMic",
		version.OriginalFilename: "KoudaiMic.exe",
	} {
		check(vi.Set(0x0404, k, v))
	}
	rs.SetVersionInfo(vi)
	f, err := os.Create(*out)
	check(err)
	check(rs.WriteObject(f, winres.ArchAMD64))
	check(f.Close())
	if *preview != "" {
		f, err := os.Create(*preview)
		check(err)
		check(png.Encode(f, images[0]))
		check(f.Close())
	}
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

// draw 以 8x8 超取樣畫出 size x size 的圖示，座標以 1x1 為單位。
func draw(size int) image.Image {
	const ss = 8
	dark, paper := [3]float64{0x1d, 0x21, 0x1f}, [3]float64{0xf3, 0xf1, 0xea}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	stroke := .055
	if size <= 24 {
		stroke = .08 // 小尺寸加粗，線條才不會糊掉
	}
	for y := range size {
		for x := range size {
			var disc, mic float64
			for sy := range ss {
				for sx := range ss {
					u := (float64(x) + (float64(sx)+.5)/ss) / float64(size)
					v := (float64(y) + (float64(sy)+.5)/ss) / float64(size)
					if math.Hypot(u-.5, v-.5) > .5 {
						continue
					}
					disc++
					if microphone(u-.5, v, stroke) {
						mic++
					}
				}
			}
			if disc == 0 {
				continue
			}
			m := mic / disc
			mix := func(i int) uint8 { return uint8(dark[i]*(1-m) + paper[i]*m + .5) }
			img.SetNRGBA(x, y, color.NRGBA{mix(0), mix(1), mix(2), uint8(disc / (ss * ss) * 255)})
		}
	}
	return img
}

func microphone(u, v, stroke float64) bool {
	capsule := math.Hypot(u, v-math.Max(.29, math.Min(.45, v))) < .105
	ring := math.Hypot(u, v-.45)
	arc := v > .45 && math.Abs(ring-.19) < stroke/2
	stem := math.Abs(u) < stroke/2 && v > .64 && v < .76
	base := math.Abs(u) < .11 && math.Abs(v-.76) < stroke/2
	return capsule || arc || stem || base
}
