# 開啟 KoudaiMic.exe、擷取視窗內容後關閉。只會結束自己啟動的程序。
param([Parameter(Mandatory)][string]$Exe, [Parameter(Mandatory)][string]$Out, [string[]]$Arguments = @(), [int]$WaitMs = 2500, [switch]$KeepOpen)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing
Add-Type @"
using System; using System.Text; using System.Runtime.InteropServices;
public static class Shot {
  public struct RECT { public int L, T, R, B; }
  public delegate bool EnumProc(IntPtr h, IntPtr p);
  [DllImport("user32.dll")] public static extern bool EnumWindows(EnumProc f, IntPtr p);
  [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetClassName(IntPtr h, StringBuilder s, int n);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  [DllImport("user32.dll")] public static extern bool GetClientRect(IntPtr h, out RECT r);
  [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr h, IntPtr dc, uint f);
  [DllImport("user32.dll")] public static extern uint GetDpiForWindow(IntPtr h);
  [DllImport("user32.dll")] public static extern int GetWindowLong(IntPtr h, int i);
  [DllImport("user32.dll")] public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr c);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
  public static IntPtr Find(uint pid) {
    IntPtr found = IntPtr.Zero;
    EnumWindows((h, p) => { uint q; GetWindowThreadProcessId(h, out q); var c = new StringBuilder(64); GetClassName(h, c, 64);
      if (q == pid && IsWindowVisible(h) && c.ToString().StartsWith("KoudaiMicWindow")) { found = h; return false; } return true; }, IntPtr.Zero);
    return found;
  }
}
"@
[void][Shot]::SetThreadDpiAwarenessContext([IntPtr](-4))
$p = if ($Arguments.Count) { Start-Process $Exe -ArgumentList $Arguments -PassThru } else { Start-Process $Exe -PassThru }
$h = [IntPtr]::Zero
for ($i = 0; $i -lt 100 -and $h -eq [IntPtr]::Zero -and -not $p.HasExited; $i++) { Start-Sleep -Milliseconds 100; $h = [Shot]::Find($p.Id) }
if ($h -eq [IntPtr]::Zero) { if (-not $p.HasExited) { $p.Kill() }; throw '視窗沒有出現' }
Start-Sleep -Milliseconds $WaitMs
$w = New-Object Shot+RECT; $c = New-Object Shot+RECT
[void][Shot]::GetWindowRect($h, [ref]$w); [void][Shot]::GetClientRect($h, [ref]$c)
$bmp = New-Object Drawing.Bitmap ($w.R - $w.L), ($w.B - $w.T)
$g = [Drawing.Graphics]::FromImage($bmp); $dc = $g.GetHdc()
[void][Shot]::PrintWindow($h, $dc, 2); $g.ReleaseHdc($dc); $g.Dispose()
$bmp.Save($Out); $bmp.Dispose()
$title = New-Object Text.StringBuilder 100; [void][Shot]::GetWindowText($h, $title, 100)
$resizable = ([Shot]::GetWindowLong($h, -16) -band 0x50000) -ne 0
'{0}：標題「{1}」 內容區 {2}x{3} DPI {4} 可縮放={5}' -f (Split-Path $Out -Leaf), $title, $c.R, $c.B, [Shot]::GetDpiForWindow($h), $resizable
if ($KeepOpen) { return $p.Id }
[void][Shot]::PostMessage($h, 0x10, [IntPtr]::Zero, [IntPtr]::Zero)
if (-not $p.WaitForExit(5000)) { '關閉視窗後 5 秒仍未結束，強制關閉'; $p.Kill() } else { "關閉視窗後程式結束，代碼 $($p.ExitCode)" }
