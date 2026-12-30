# 收集實際連結進 KoudaiMic.exe 的套件授權，寫成 app\THIRD-PARTY-NOTICES.txt。由 build.ps1 呼叫。
param([Parameter(Mandatory)][string]$Out)
if (-not (Test-Path $Out)) { New-Item -ItemType File $Out | Out-Null } # main.go 內嵌這個檔案，沒有它 go list 會失敗
$sep = '=' * 78
$text = [Text.StringBuilder]::new()
function Add-Notice([string]$title, [string[]]$files) {
    [void]$text.AppendLine($sep).AppendLine($title).AppendLine($sep).AppendLine()
    foreach ($f in $files) { [void]$text.AppendLine((Get-Content $f -Raw).Replace("`r", '').Trim()).AppendLine() }
}
[void]$text.AppendLine('口袋麥（KoudaiMic）使用了以下第三方軟體。').AppendLine()
[void]$text.AppendLine("VB-CABLE 屬於 VB-Audio，來源 https://www.vb-cable.com/ ，安裝包原封不動隨附。").AppendLine('VB-CABLE is a donationware, all participations are welcome.').AppendLine()
Add-Notice "Go $((go env GOVERSION))（標準函式庫與執行環境）" @("$(go env GOROOT)\LICENSE")
$modules = go list -deps -f '{{with .Module}}{{if .Version}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' . | Sort-Object -Unique
if ($LASTEXITCODE -or -not $modules) { throw '列不出相依套件' }
foreach ($m in $modules) {
    $path, $version, $dir = $m.Split('|')
    $files = Get-ChildItem $dir -File | Where-Object Name -Match '^(LICEN[SC]E|COPYING|NOTICE|PATENTS)' | ForEach-Object FullName
    if (-not $files) { throw "$path 沒有授權檔" }
    Add-Notice "$path $version" $files
    if ($path -eq 'github.com/jchv/go-webview2') {
        Add-Notice 'Microsoft WebView2Loader（隨 go-webview2 內嵌）' @("$dir\webviewloader\sdk\LICENSE.txt")
    }
}
Add-Notice 'libopus（github.com/kazzmir/opus-go 由它轉譯而來）' @("$PSScriptRoot\libopus-COPYING.txt")
[IO.File]::WriteAllText($Out, $text.ToString().Replace("`r`n", "`n"), [Text.UTF8Encoding]::new($false))
