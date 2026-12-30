package runner

import (
	"flag"
)

// Bind 登記 headless 的參數，正式程式與測試用命令共用。
func (o *Options) Bind(fs *flag.FlagSet) {
	fs.StringVar(&o.WAV, "wav", "received.wav", "把收到的聲音寫到這個 WAV")
	fs.StringVar(&o.LinkFile, "link-file", "", "把連結寫到這個檔案，不印在畫面上")
	fs.StringVar(&o.IP, "ip", "", "連結裡只放這個 IPv4（127.0.0.1 代表只在本機測試）")
	fs.StringVar(&o.Output, "output", "", "改播到名稱含這段文字的播放裝置，不寫 WAV")
	fs.Float64Var(&o.Volume, "volume", 1, "搭配 --output 的音量，0 到 1")
	fs.DurationVar(&o.Duration, "duration", 0, "執行多久後結束，例如 30s")
}
