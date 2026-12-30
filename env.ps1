# 設定只在這個 PowerShell 工作階段有效的 Go 環境。系統有相容的 Go 就用它，沒有就下載官方版到 .tools/。
# 用法：. .\env.ps1
$ErrorActionPreference = 'Stop'
$goVersion = '1.27.5'
$goSha256 = 'd32fac0b088b92c35df5c230fd5e8a71f3b68c5196c5c53dd349cbcb989e1847'
$root = $PSScriptRoot
$tools = Join-Path $root '.tools'

function Test-Go([string]$exe) {
    if ((& $exe version) -match 'go(\d+)\.(\d+)(?:\.(\d+))?') {
        return [version]"$($Matches[1]).$($Matches[2]).$([int]$Matches[3])" -ge [version]$goVersion
    }
    return $false
}

$system = Get-Command go -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not ($system -and $system.Source -notlike "$tools*" -and (Test-Go $system.Source))) {
    if (-not (Test-Path "$tools\go\bin\go.exe")) {
        New-Item -ItemType Directory -Force $tools | Out-Null
        $zip = Join-Path $tools 'go.zip'
        & "$env:SystemRoot\System32\curl.exe" -fsSL -o $zip "https://go.dev/dl/go$goVersion.windows-amd64.zip"
        if ($LASTEXITCODE) { throw '下載 Go 失敗' }
        if ((Get-FileHash $zip -Algorithm SHA256).Hash -ne $goSha256) { throw 'Go 壓縮檔的 SHA-256 不符' }
        & "$env:SystemRoot\System32\tar.exe" -xf $zip -C $tools
        if ($LASTEXITCODE) { throw '解開 Go 失敗' }
        Remove-Item $zip
    }
    $env:GOROOT = "$tools\go"
    $env:PATH = "$tools\go\bin;$env:PATH"
}
$env:GOPATH = "$tools\gopath"
$env:GOCACHE = "$tools\gocache"
$env:GOTOOLCHAIN = 'local'
$env:CGO_ENABLED = '0'

# go:embed 不能引用模組外的檔案，所以核對過再複製一份進去。
$zip = 'VBCABLE_Driver_Pack46.zip'
$source = Join-Path $root "third_party\vbcable\$zip"
if ((Get-FileHash $source -Algorithm SHA256).Hash -ne 'bc44e8974191a5a2427d6c979e2dab08dbb09925f3f435dfa2f0ba3e45b6eb90') {
    throw 'VB-CABLE 安裝包的 SHA-256 不符，停止建置'
}
Copy-Item $source (Join-Path $root "app\internal\vbcable\payload\$zip") -Force
