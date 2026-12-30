//go:build windows

package main

import (
	"koudaimic/internal/controller"
	"koudaimic/internal/link"
)

// demoStates 是檢查版面用的假狀態，不會碰網路、音訊裝置或設定。
var demoStates = func() map[string]controller.State {
	qr, _ := link.QR("https://example.invalid/koudai-mic/#1.DEMODEMO." +
		"00000000000000000000000000000000.AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA.47810.c0a80164-c0a80165.REVNTy1QQw")
	const mic = "CABLE Output (VB-Audio Virtual Cable)"
	return map[string]controller.State{
		"setup":     {Phase: "setup", AutoDefault: true},
		"busy":      {Phase: "setup", Busy: true, AutoDefault: true},
		"declined":  {Phase: "setup", Cable: true, AutoDefault: true, Error: "剛才按了「否」，所以還沒完成。再按一次「開始準備」，並在 Windows 詢問時按「是」。"},
		"reboot":    {Phase: "reboot", AutoDefault: true},
		"waiting":   {Phase: "waiting", QR: qr, AutoDefault: true},
		"nonetwork": {Phase: "waiting", QR: qr, AutoDefault: true, Error: "找不到區域網路。請先把電腦連上和手機相同的 Wi-Fi 或網路線。"},
		"connected": {Phase: "connected", QR: qr, Phone: "iPhone", LatencyMs: 62, MicName: mic, AutoDefault: true},
		"muted":     {Phase: "connected", QR: qr, Phone: "iPhone", Muted: true, LatencyMs: 62, MicName: mic},
	}
}()
