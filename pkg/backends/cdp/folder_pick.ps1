param(
  [Parameter(Mandatory=$true)][string]$Path,
  [int]$TimeoutMs = 8000
)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type @'
using System;
using System.Text;
using System.Runtime.InteropServices;
public class DivvyFolderPicker {
  public delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);
  [DllImport("user32.dll")] public static extern bool EnumWindows(EnumWindowsProc cb, IntPtr lParam);
  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr hWnd);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetClassName(IntPtr hWnd, StringBuilder sb, int max);
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr hWnd, int cmd);
  [DllImport("user32.dll")] public static extern bool BringWindowToTop(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr hWnd, uint msg, IntPtr wp, IntPtr lp);
  [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint pid);
  [DllImport("user32.dll")] public static extern bool AttachThreadInput(uint a, uint b, bool attach);
  [DllImport("kernel32.dll")] public static extern uint GetCurrentThreadId();
}
'@

function Get-DialogHandles {
  $list = New-Object System.Collections.ArrayList
  $cb = [DivvyFolderPicker+EnumWindowsProc]{
    param($h, $l)
    try {
      if ([DivvyFolderPicker]::IsWindowVisible($h)) {
        $sb = New-Object System.Text.StringBuilder 64
        [void][DivvyFolderPicker]::GetClassName($h, $sb, 64)
        if ($sb.ToString() -eq '#32770') { [void]$list.Add($h) }
      }
    } catch {}
    return $true
  }
  [void][DivvyFolderPicker]::EnumWindows($cb, [IntPtr]::Zero)
  return $list
}

$deadline = [DateTime]::UtcNow.AddMilliseconds($TimeoutMs)
$dialog = [IntPtr]::Zero
while ([DateTime]::UtcNow -lt $deadline) {
  $handles = Get-DialogHandles
  if ($handles.Count -gt 0) {
    $fg = [DivvyFolderPicker]::GetForegroundWindow()
    if ($handles -contains $fg) { $dialog = $fg } else { $dialog = $handles[$handles.Count - 1] }
    break
  }
  Start-Sleep -Milliseconds 120
}
if ($dialog -eq [IntPtr]::Zero) {
  Write-Output 'NO_DIALOG'
  exit 2
}

[void][DivvyFolderPicker]::ShowWindow($dialog, 9)
$fg = [DivvyFolderPicker]::GetForegroundWindow()
if ($fg -ne $dialog) {
  $pidFg = 0; $pidDlg = 0
  $tidFg = [DivvyFolderPicker]::GetWindowThreadProcessId($fg, [ref]$pidFg)
  $tidDlg = [DivvyFolderPicker]::GetWindowThreadProcessId($dialog, [ref]$pidDlg)
  $tidMe = [DivvyFolderPicker]::GetCurrentThreadId()
  [void][DivvyFolderPicker]::AttachThreadInput($tidMe, $tidFg, $true)
  [void][DivvyFolderPicker]::SetForegroundWindow($dialog)
  [void][DivvyFolderPicker]::BringWindowToTop($dialog)
  [void][DivvyFolderPicker]::AttachThreadInput($tidMe, $tidFg, $false)
}

$oldClip = $null
try { $oldClip = Get-Clipboard -Raw -Format Text } catch {}
Set-Clipboard -Value $Path
Start-Sleep -Milliseconds 250
[System.Windows.Forms.SendKeys]::SendWait('^l')
Start-Sleep -Milliseconds 550
[System.Windows.Forms.SendKeys]::SendWait('^a')
[System.Windows.Forms.SendKeys]::SendWait('^v')
Start-Sleep -Milliseconds 350
[System.Windows.Forms.SendKeys]::SendWait('{ENTER}')
Start-Sleep -Milliseconds 1100
[void][DivvyFolderPicker]::PostMessage($dialog, 0x0111, [IntPtr]1, [IntPtr]::Zero)
Start-Sleep -Milliseconds 900

$still = $false
foreach ($h in (Get-DialogHandles)) { if ($h -eq $dialog) { $still = $true } }
if ($still) {
  [void][DivvyFolderPicker]::PostMessage($dialog, 0x0010, [IntPtr]::Zero, [IntPtr]::Zero)
  if ($null -ne $oldClip) { try { Set-Clipboard -Value $oldClip } catch {} }
  Write-Output 'DIALOG_STILL_OPEN'
  exit 3
}
if ($null -ne $oldClip) { try { Set-Clipboard -Value $oldClip } catch {} }
Write-Output 'OK'
