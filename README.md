# 口袋麥

用 iPhone 當 Windows 電腦的麥克風。手機不用裝 App，不用註冊帳號：用相機掃一下電腦上的 QR code 就能開始。

## 怎麼用

1. **在電腦[下載 `KoudaiMic.exe`](https://github.com/LHTsung/koudai-mic/releases/latest/download/KoudaiMic.exe) 並打開。**
   如果出現藍色的「Windows 已保護您的電腦」，按「**其他資訊**」，再按「**仍要執行**」。這是因為程式沒有購買簽章，不是偵測到病毒。
   第一次使用要按「**開始準備**」，Windows 詢問是否允許變更時按「**是**」。如果畫面請你重新開機，開機後再打開一次。
2. **用 iPhone 的「相機」掃描畫面上的 QR code**，點跳出來的網頁，用 Safari 開啟。手機和電腦要在同一個 Wi-Fi。
3. **按「開始」，再按「允許」使用麥克風。** 手機顯示「電腦正在收音」就完成了。

連線期間，Windows 的預設麥克風會自動換成手機，結束後會換回來。如果 Discord、LINE、Teams 收不到聲音，請在它的設定裡把麥克風選成 `CABLE Output (VB-Audio Virtual Cable)`。

下次只要打開電腦上的口袋麥，再重開手機上那個網頁按「開始」即可。

## 常見問題

**手機一直顯示「連不到電腦」**
- 手機和電腦要在同一個網路，手機不能只用行動網路。
- 關掉電腦和手機上的 VPN。
- 公司、學校、飯店或「訪客」Wi-Fi 常會禁止裝置互連。可以改開 iPhone 的「個人熱點」，讓電腦連上去再掃一次。
- 電腦換過網路後，QR code 會跟著更新，請重新掃描。

**手機說沒有麥克風權限**
點 Safari 網址列左側的圖示，打開「網站設定」，把麥克風改成「允許」。

**連上了，但 App 收不到聲音**
先看電腦上的音量條有沒有跟著聲音動。有動，表示聲音已經進到電腦，請到那個 App 的設定把麥克風選成 `CABLE Output (VB-Audio Virtual Cable)`。

**畫面說 VB-CABLE 被停用了**
到「設定 → 系統 → 音效 → 所有音效裝置」，把 `CABLE Input` 和 `CABLE Output` 都改成「允許」。

**手機可以鎖定螢幕或切到別的 App 嗎？**
可以切到別的 App，但不要關掉那個網頁分頁。網頁會盡量讓螢幕保持開啟；如果收音停了，回到網頁就會重新連線。

**錄樂器或音樂時聲音怪怪的**
把手機網頁下方的「降低環境噪音」關掉。

**把 `KoudaiMic.exe` 搬到別的資料夾後，又要準備一次**
防火牆規則只允許原本位置的那個檔案，所以搬過之後要再按一次「開始準備」。VB-CABLE 不會重裝。

**連結不小心傳給別人了**
按「更換 QR code」，舊的連結立刻失效。

**怎麼移除？**
關掉口袋麥，在它所在的資料夾開啟終端機，執行 `.\KoudaiMic.exe --uninstall`，會移除防火牆規則與設定，最後刪掉 `KoudaiMic.exe`。VB-CABLE 會保留，需要的話到 Windows「已安裝的應用程式」移除。

**聲音會傳到網路上嗎？**
不會。聲音加密後直接從手機傳到電腦。手機網頁本身是從網路載入的，但連線資訊放在網址 `#` 之後，瀏覽器不會把這段送給網站。

## 系統需求

- Windows 10 或 11（64 位元 x64），以及 Microsoft Edge WebView2 Runtime。Windows 11 已內建；缺少時程式會帶你到微軟的下載頁。
- iPhone 使用 Safari。

## 運作原理

```
iPhone Safari ──WebRTC（Opus、加密、只走區網）──▶ KoudaiMic.exe ──WASAPI──▶ CABLE Input ══▶ CABLE Output ──▶ 各種 App
```

- **沒有信令伺服器。** QR code 裡有電腦的區網位址、port、ICE 帳密與 DTLS 憑證指紋，手機靠這些自己組出 WebRTC answer。電腦端是 ICE-lite：收到第一個 STUN 封包時先驗證密碼，通過才建立連線；驗證失敗就丟棄，不回應。
- **聲音。** Opus 解成 48 kHz，經過自適應緩衝（平常 40 毫秒，網路差時最多 200 毫秒），掉包用 FEC 或 PLC 補上，手機與音效卡的時鐘差用 ±0.5% 以內的重取樣吸收，所以延遲不會越積越多。
- **準備步驟。** 只要求一次系統管理員權限，做兩件事：安裝 VB-CABLE，以及加一條名為 `KoudaiMic` 的防火牆規則（只允許這個 exe、UDP 47810–47830、同一個子網路）。VB-CABLE 安裝程式會改掉預設喇叭與麥克風，口袋麥會改回原本的。
- **預設麥克風。** 切換前先把原本的裝置存檔，所以就算程式當掉，下次啟動也會還原。你中途自己改過預設麥克風的話，它不會覆蓋。
- **檔案位置。** 設定與 log 在 `%LOCALAPPDATA%\KoudaiMic`。`config.json` 含有連線密碼與私鑰，不要分享；log 不會記錄這些內容。

| 位置 | 內容 |
|---|---|
| `docs/` | 手機網頁（靜態檔案，要放在 HTTPS 網站上） |
| `app/ui/` | 電腦視窗的介面 |
| `app/internal/receiver` | UDP、ICE、WebRTC |
| `app/internal/audio` | 緩衝、補音、重取樣 |
| `app/internal/controller` | 電腦端狀態機與預設裝置還原 |
| `app/internal/setup` | 提權後的準備步驟 |
| `app/internal/platform` | Windows 專屬：WASAPI、視窗、防火牆查詢、提權 |
| `app/cmd/headless` | 跨平台的測試用接收端 |
| `e2e/` | 端對端測試與截圖工具 |

## 從原始碼建置

需要 Windows 與 PowerShell 7。不需要 C 編譯器；系統沒有合適的 Go 時，會下載官方版本到專案的 `.tools\`，不會安裝到系統。

```powershell
.\build.ps1                               # 檢查、測試並產生 dist\KoudaiMic.exe
.\build.ps1 -PageUrl https://example.com/ # 換成自己的手機頁網址
```

把 `docs/` 放到任何 HTTPS 靜態網站（例如 GitHub Pages）就是手機頁，網址要和 `-PageUrl` 相同。預設為 `https://lhtsung.github.io/koudai-mic/`。

測試：

```powershell
. .\env.ps1                         # 設定這個工作階段的 Go
cd app; go vet ./...; go test ./...

cd ..\e2e; npm install              # 需要 Node.js 與 Google Chrome
node run.mjs                        # 端對端：Chrome 假麥克風 → 接收端 → 檢查 WAV
node phone-shots.mjs                # 手機頁各狀態截圖
.\window-shot.ps1 -Exe ..\dist\KoudaiMic.exe -Out artifacts\pc.png -Arguments '--demo','waiting'
```

開發用參數：`--demo <setup|busy|declined|reboot|waiting|nonetwork|connected|muted>` 用假狀態開視窗；`--headless` 不開視窗，印出連結並把聲音寫成 WAV（加 `--ip 127.0.0.1` 只在本機測試）；`--data-dir` 換設定位置；`--page` 換手機頁網址。

## 授權與出處

- 本專案的程式碼採用 [MIT 授權](LICENSE)，**不包含** `third_party/vbcable/` 的內容，也不包含內嵌在 `KoudaiMic.exe` 裡的 VB-CABLE 安裝包；那些屬於 VB-Audio，適用它自己的授權條款。
- **VB-CABLE** 屬於 VB-Audio，來源 <https://www.vb-cable.com/>。VB-CABLE is a donationware, all participations are welcome. 本專案原封不動附上官方的 `VBCABLE_Driver_Pack46.zip`（SHA-256 `bc44e8974191a5a2427d6c979e2dab08dbb09925f3f435dfa2f0ba3e45b6eb90`）。覺得好用請到官網支持作者。
- 其他第三方軟體的授權在 [THIRD-PARTY-NOTICES.txt](app/THIRD-PARTY-NOTICES.txt)，也可以執行 `KoudaiMic.exe --licenses` 查看。
