# 重新產生 app\rsrc_windows_amd64.syso
param([string]$Version = '1.0.0.0')
. "$PSScriptRoot\..\..\env.ps1"
Push-Location "$PSScriptRoot\mkres"
try { go run . -out ..\..\rsrc_windows_amd64.syso -version $Version; if ($LASTEXITCODE) { throw '產生資源失敗' } } finally { Pop-Location }
