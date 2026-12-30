# 檢查、測試並產生 dist\KoudaiMic.exe。
#   .\build.ps1                      正式建置
#   .\build.ps1 -PageUrl https://…/  換手機頁網址
#   .\build.ps1 -SkipTests           略過 vet 與單元測試
param([string]$PageUrl, [switch]$SkipTests)
. "$PSScriptRoot\env.ps1"
if ($PageUrl -and $PageUrl -notmatch '^https?://[^\s"#]+$') { throw '-PageUrl 不是有效的網址' }

function Invoke-Go {
    & go @args
    if ($LASTEXITCODE) { throw "go $($args[0]) 失敗" }
}

Push-Location "$root\app"
try {
    & "$root\app\tools\notices.ps1" -Out "$root\app\THIRD-PARTY-NOTICES.txt"
    if (-not $SkipTests) {
        Invoke-Go vet ./...
        Invoke-Go test ./...
    }
    $dist = "$root\dist"
    New-Item -ItemType Directory -Force $dist | Out-Null
    $flags = '-H=windowsgui -s -w'
    if ($PageUrl) { $flags += " -X main.PageURL=$PageUrl" }
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
    Invoke-Go build -trimpath -ldflags $flags -o "$dist\KoudaiMic.exe" .
    Copy-Item "$root\app\THIRD-PARTY-NOTICES.txt" $dist -Force
    $exe = Get-Item "$dist\KoudaiMic.exe"
    "{0}`n大小    {1:N0} bytes（{2:N1} MB）`nSHA-256 {3}" -f $exe.FullName, $exe.Length, ($exe.Length / 1MB),
        (Get-FileHash $exe -Algorithm SHA256).Hash.ToLower()
} finally {
    Pop-Location
    Remove-Item Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue
}
