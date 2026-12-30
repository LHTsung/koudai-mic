//go:build windows

// 口袋麥：把 iPhone 當成 Windows 的麥克風。
package main

import (
	"context"
	_ "embed"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"

	"koudaimic/internal/controller"
	"koudaimic/internal/logx"
	"koudaimic/internal/platform"
	"koudaimic/internal/runner"
	"koudaimic/internal/setup"
	"koudaimic/internal/vbcable"

	"golang.org/x/sys/windows"
)

// PageURL 是手機頁的網址，可用 -ldflags "-X main.PageURL=..." 或 --page 覆寫。
var PageURL = "https://lhtsung.github.io/koudai-mic/"

//go:embed ui/index.html
var uiHTML string

//go:embed THIRD-PARTY-NOTICES.txt
var notices []byte

const (
	windowWidth  = 420
	windowHeight = 640
	webview2URL  = "https://developer.microsoft.com/microsoft-edge/webview2/"
)

func main() {
	// 程式多半放在「下載」資料夾；只准從 System32 載入 DLL。
	_ = windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32)

	var o runner.Options
	page := flag.String("page", PageURL, "手機頁網址")
	dataDir := flag.String("data-dir", "", "設定與 log 的位置（開發用）")
	demo := flag.String("demo", "", "用假狀態開視窗：setup、reboot、waiting、connected、muted（開發用）")
	headless := flag.Bool("headless", false, "不開視窗，印出連結並把聲音寫成 WAV")
	uninstall := flag.Bool("uninstall", false, "移除防火牆規則與設定，不動 VB-CABLE")
	licenses := flag.Bool("licenses", false, "顯示第三方軟體授權")
	elevatedSetup := flag.Bool("elevated-setup", false, "內部使用")
	elevatedUninstall := flag.Bool("elevated-uninstall", false, "內部使用")
	o.Bind(flag.CommandLine)
	attachConsole()
	flag.Parse()

	dir := *dataDir
	if dir == "" {
		var err error
		if dir, err = platform.DataDir(); err != nil {
			platform.Tell("找不到使用者資料夾，無法儲存設定。")
			os.Exit(1)
		}
	}
	configPath := filepath.Join(dir, "config.json")
	win := &platform.Windows{}

	if *headless {
		o.Config, o.Page = configPath, *page
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if err := runner.Headless(ctx, o); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *licenses {
		path := filepath.Join(dir, "THIRD-PARTY-NOTICES.txt")
		if os.MkdirAll(dir, 0o700) == nil && os.WriteFile(path, notices, 0o600) == nil {
			win.OpenURL(path)
		}
		return
	}
	logFile := logx.Open(filepath.Join(dir, "koudaimic.log"))
	switch {
	case *elevatedSetup:
		os.Exit(setup.Elevated(win, win.ExePath(), vbcable.Zip))
	case *elevatedUninstall:
		setup.RemoveFirewallRule(win)
		if platform.HasFirewallRule() {
			os.Exit(1)
		}
		return
	case *uninstall:
		runUninstall(win, dir, configPath, func() { logFile.Close() })
		return
	}

	if *demo == "" && !platform.AcquireSingleInstance() {
		return
	}
	if !platform.WebView2Installed() {
		if platform.Ask("這台電腦缺少 Microsoft Edge WebView2 Runtime，口袋麥的視窗需要它才能顯示。\n\n要開啟微軟的下載頁嗎？安裝「Evergreen Bootstrapper」後再打開口袋麥即可。") {
			win.OpenURL(webview2URL)
		}
		return
	}
	if err := runWindow(win, controller.Options{ConfigPath: configPath, Page: *page}, dir, *demo); err != nil {
		log.Printf("無法啟動：%v", err)
		platform.Tell("口袋麥無法啟動：" + err.Error())
		os.Exit(1)
	}
}

func runWindow(win *platform.Windows, o controller.Options, dir, demo string) error {
	// 頁面的 ready 一定在 Run 開始之後才會到，那時 ctl 已經設定好。
	var ctl *controller.Controller
	demoState, isDemo := demoStates[demo]
	var w *platform.Window
	w, err := platform.NewWindow(platform.WindowOptions{
		Title: "口袋麥", HTML: uiHTML, DataPath: filepath.Join(dir, "WebView2"),
		Width: windowWidth, Height: windowHeight, Extra: isDemo,
		OnAction: func(name, value string) {
			switch {
			case isDemo:
				if name == "ready" {
					w.Call("render", demoState)
					w.Call("level", 0.62)
				}
			case ctl != nil:
				go ctl.Action(name, value) // 不讓視窗執行緒等狀態機
			}
		},
		OnEndSession: func() {
			if ctl != nil {
				ctl.Stop()
			}
		},
	})
	if err != nil {
		return err
	}
	win.Window = w.Handle
	if !isDemo {
		o.Render = func(s controller.State) { w.Call("render", s) }
		o.Level = func(v float64) { w.Call("level", v) }
		if ctl, err = controller.Start(o, win); err != nil {
			return err
		}
	}
	w.Run()
	if ctl != nil {
		ctl.Stop()
	}
	return nil
}

func runUninstall(win *platform.Windows, dir, configPath string, closeLog func()) {
	if !platform.AcquireSingleInstance() {
		platform.Tell("請先關閉口袋麥，再執行解除安裝。")
		return
	}
	if _, err := os.Stat(configPath); err == nil {
		if err = controller.RestoreMic(configPath, win); err != nil {
			log.Printf("還原麥克風失敗：%v", err)
		}
	}
	if platform.HasFirewallRule() {
		if err := win.RunElevatedUninstall(); err != nil {
			platform.Tell("防火牆規則沒有移除成功。請再執行一次，並在 Windows 詢問時按「是」。")
			return
		}
	}
	closeLog()
	if err := os.RemoveAll(dir); err != nil {
		platform.Tell("防火牆規則已移除，但設定資料夾還在使用中。請稍後自行刪除：\n" + dir)
		return
	}
	platform.Tell("已移除口袋麥的防火牆規則與設定。\n\nVB-CABLE 沒有移除，需要的話請到 Windows 的「已安裝的應用程式」處理。最後把 KoudaiMic.exe 刪掉即可。")
}

// attachConsole 讓從終端機執行的 GUI 程式也看得到輸出；已重新導向時不動。
func attachConsole() {
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		return
	}
	const parent = ^uintptr(0)
	if r, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole").Call(parent); r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
		os.Stdout, os.Stderr = f, f
		log.SetOutput(f)
	}
}
