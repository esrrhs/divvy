param(
  [Parameter(Mandatory=$true)][string]$Path,
  [int]$TimeoutMs = 8000
)
$ErrorActionPreference = 'Stop'
Add-Type @'
using System;
using System.Text;
using System.Collections.Generic;
using System.Runtime.InteropServices;
public class DivvyFolderPicker2 {
  public delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);
  [DllImport("user32.dll")] public static extern bool EnumWindows(EnumWindowsProc cb, IntPtr lParam);
  [DllImport("user32.dll")] public static extern bool EnumChildWindows(IntPtr parent, EnumWindowsProc cb, IntPtr lParam);
  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr hWnd);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetClassName(IntPtr hWnd, StringBuilder sb, int max);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr hWnd, StringBuilder sb, int max);
  [DllImport("user32.dll")] public static extern int GetDlgCtrlID(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr hWnd, uint msg, IntPtr wp, IntPtr lp);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern IntPtr SendMessage(IntPtr hWnd, uint msg, IntPtr wp, string lp);
  [DllImport("user32.dll")] public static extern IntPtr SendMessage(IntPtr hWnd, uint msg, IntPtr wp, IntPtr lp);

  public static List<IntPtr> Dialogs() {
    var list = new List<IntPtr>();
    EnumWindows((h, l) => {
      if (!IsWindowVisible(h)) return true;
      var sb = new StringBuilder(64);
      GetClassName(h, sb, 64);
      if (sb.ToString() == "#32770") list.Add(h);
      return true;
    }, IntPtr.Zero);
    return list;
  }
  public static List<IntPtr> Children(IntPtr parent) {
    var list = new List<IntPtr>();
    EnumChildWindows(parent, (h, l) => { list.Add(h); return true; }, IntPtr.Zero);
    return list;
  }
  public static string ClassOf(IntPtr h) { var sb=new StringBuilder(128); GetClassName(h,sb,128); return sb.ToString(); }
  public static string TextOf(IntPtr h) { var sb=new StringBuilder(256); GetWindowText(h,sb,256); return sb.ToString(); }
  public static bool SetPathAndSelect(IntPtr dialog, string path) {
    IntPtr edit = IntPtr.Zero, button = IntPtr.Zero;
    long editWidth = 0;
    foreach (var h in Children(dialog)) {
      if (!IsWindowVisible(h)) continue;
      var cls = ClassOf(h);
      var id = GetDlgCtrlID(h);
      if (cls == "Edit") {
        if (id == 1152) { edit = h; break; }
      }
    }
    if (edit == IntPtr.Zero) {
      foreach (var h in Children(dialog)) {
        if (!IsWindowVisible(h)) continue;
        if (ClassOf(h) != "Edit") continue;
        RECT r; if (!GetWindowRect(h, out r)) continue;
        long w = (long)r.R - r.L;
        if (w > editWidth) { editWidth = w; edit = h; }
      }
    }
    if (edit == IntPtr.Zero) return false;
    SendMessage(edit, 0x000C, IntPtr.Zero, path);
    foreach (var h in Children(dialog)) {
      if (!IsWindowVisible(h)) continue;
      if (ClassOf(h) != "Button") continue;
      if (GetDlgCtrlID(h) == 1) { button = h; break; }
    }
    if (button == IntPtr.Zero) {
      foreach (var h in Children(dialog)) {
        if (!IsWindowVisible(h)) continue;
        if (ClassOf(h) != "Button") continue;
        var t = TextOf(h);
        if (t.Contains("选择") || t.Contains("Select") || t.Contains("确定") || t.Contains("OK")) { button = h; break; }
      }
    }
    if (button == IntPtr.Zero) return false;
    SendMessage(button, 0x00F5, IntPtr.Zero, IntPtr.Zero); // BM_CLICK
    return true;
  }
  [StructLayout(LayoutKind.Sequential)] public struct RECT { public int L,T,R,B; }
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
}
'@
$deadline = [DateTime]::UtcNow.AddMilliseconds($TimeoutMs)
$dialog = [IntPtr]::Zero
while ([DateTime]::UtcNow -lt $deadline) {
  $dialogs = [DivvyFolderPicker2]::Dialogs()
  if ($dialogs.Count -gt 0) { $dialog = $dialogs[$dialogs.Count - 1]; break }
  Start-Sleep -Milliseconds 120
}
if ($dialog -eq [IntPtr]::Zero) { Write-Output 'NO_DIALOG'; exit 2 }
Start-Sleep -Milliseconds 350
if (-not [DivvyFolderPicker2]::SetPathAndSelect($dialog, $Path)) {
  Write-Output 'SET_FAILED'
  [void][DivvyFolderPicker2]::PostMessage($dialog, 0x0010, [IntPtr]::Zero, [IntPtr]::Zero)
  exit 3
}
$deadline = [DateTime]::UtcNow.AddMilliseconds(3000)
while ([DateTime]::UtcNow -lt $deadline) {
  $still = $false
  foreach ($h in [DivvyFolderPicker2]::Dialogs()) { if ($h -eq $dialog) { $still = $true } }
  if (-not $still) { Write-Output 'OK'; exit 0 }
  Start-Sleep -Milliseconds 100
}
[void][DivvyFolderPicker2]::PostMessage($dialog, 0x0010, [IntPtr]::Zero, [IntPtr]::Zero)
Write-Output 'DIALOG_STILL_OPEN'
exit 4
