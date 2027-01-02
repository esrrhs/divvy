param(
  [Parameter(Mandatory=$true)][string]$Action,
  [long]$Hwnd = 0,
  [string]$TextFile = '',
  [string]$Strategy = 'auto',
  [string]$AutomationId = '',
  [string]$NameRegex = '',
  [double]$ClickX = -1,
  [double]$ClickY = -1,
  [double]$FromLeft = 0,
  [double]$FromBottom = 0,
  [string]$SubmitKeys = '{ENTER}',
  [string]$SendButtonRegex = '(?i)^(send|submit|send message|发送|发送消息|提交|提交消息)$',
  [string]$OutFile = '',
  [int]$MaxNodes = 6000,
  [int]$Scale = 3
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
$OutputEncoding = [Console]::OutputEncoding

Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type -AssemblyName System.Windows.Forms

Add-Type @"
using System;
using System.Text;
using System.Runtime.InteropServices;
public static class DivvyNative {
    public delegate bool EnumProc(IntPtr hWnd, IntPtr lParam);
    [DllImport("user32.dll")] public static extern bool EnumChildWindows(IntPtr parent, EnumProc cb, IntPtr lParam);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetClassName(IntPtr hWnd, StringBuilder sb, int max);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr hWnd, StringBuilder sb, int max);
    public static IntPtr FindChromeRenderChild(IntPtr parent) {
        IntPtr found = IntPtr.Zero;
        EnumChildWindows(parent, (h, l) => {
            var sb = new StringBuilder(256);
            GetClassName(h, sb, 256);
            if (sb.ToString() == "Chrome_RenderWidgetHostHWND") { found = h; return false; }
            return true;
        }, IntPtr.Zero);
        return found;
    }
    [StructLayout(LayoutKind.Sequential)] public struct RECT { public int Left; public int Top; public int Right; public int Bottom; }
    [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);
    [DllImport("user32.dll")] public static extern bool SwitchToThisWindow(IntPtr hWnd, bool altTab);
    [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr hWnd, int nCmdShow);
    [DllImport("user32.dll")] public static extern bool IsIconic(IntPtr hWnd);
    [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr hWnd);
    [DllImport("user32.dll")] public static extern IntPtr GetWindow(IntPtr hWnd, uint cmd);
    [DllImport("user32.dll")] public static extern bool EnumWindows(EnumProc cb, IntPtr lParam);
    [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr hWnd, out RECT rect);
    [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] public static extern IntPtr GetAncestor(IntPtr hwnd, uint flags);
    [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint processId);
    public static System.Collections.ArrayList OwnedDialogHwnds(IntPtr owner, uint pid) {
        var list = new System.Collections.ArrayList();
        EnumWindows((h, l) => {
            if (h == owner) return true;
            if (!IsWindowVisible(h)) return true;
            uint wpid = 0;
            GetWindowThreadProcessId(h, out wpid);
            if (wpid != pid) return true;
            IntPtr own = GetWindow(h, 4);
            var cls = new StringBuilder(256);
            GetClassName(h, cls, 256);
            string name = cls.ToString();
            if (own == owner || name == "#32770") { list.Add(h.ToInt64()); }
            return true;
        }, IntPtr.Zero);
        return list;
    }
    [DllImport("user32.dll")] public static extern bool AttachThreadInput(uint idAttach, uint idAttachTo, bool fAttach);
    [DllImport("kernel32.dll")] public static extern uint GetCurrentThreadId();
    [DllImport("user32.dll")] public static extern bool SetCursorPos(int X, int Y);
    [DllImport("user32.dll")] public static extern void mouse_event(uint dwFlags, int dx, int dy, uint dwData, UIntPtr dwExtraInfo);
    [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);
    [DllImport("user32.dll")] public static extern bool ScreenToClient(IntPtr hWnd, ref POINT pt);
    [StructLayout(LayoutKind.Sequential)] public struct POINT { public int X; public int Y; }
    [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr hWnd, IntPtr hdcBlt, uint flags);
}
"@

function Write-Result($value) {
  $json = ConvertTo-Json -InputObject $value -Compress -Depth 8
  # Windows PowerShell 5.1 does not reliably honor Console.OutputEncoding
  # when stdout is redirected. Base64 makes the transport ASCII-only; divvy
  # decodes the UTF-8 JSON on its side.
  $b64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($json))
  [Console]::Out.Write($b64)
}

$script:uiaRoot = $null

function Get-Root {
  if ($script:uiaRoot -ne $null) { return $script:uiaRoot }
  if ($Hwnd -le 0) { throw 'hwnd required' }
  # Chromium/Qt shells often keep the web content in a child
  # Chrome_RenderWidgetHostHWND while the top-level window only exposes the
  # native frame (Qoder is one). Use the child as the UIA root when present.
  $target = [IntPtr]$Hwnd
  $child = [DivvyNative]::FindChromeRenderChild($target)
  if ($child -ne [IntPtr]::Zero) { $target = $child }
  $el = [System.Windows.Automation.AutomationElement]::FromHandle($target)
  if ($null -eq $el) { throw 'window not found' }
  $script:uiaRoot = $el
  return $el
}

function Get-TopTitle {
  $sb = New-Object System.Text.StringBuilder 512
  [void][DivvyNative]::GetWindowText([IntPtr]$Hwnd, $sb, 512)
  return $sb.ToString()
}

function Get-Children($element) {
  $walker = [System.Windows.Automation.TreeWalker]::RawViewWalker
  $list = New-Object System.Collections.ArrayList
  $child = $walker.GetFirstChild($element)
  while ($null -ne $child) {
    [void]$list.Add($child)
    $child = $walker.GetNextSibling($child)
  }
  return $list
}

function Get-WindowBounds {
  $rect = New-Object 'DivvyNative+RECT'
  $ok = [DivvyNative]::GetWindowRect([IntPtr]$Hwnd, [ref]$rect)
  if (-not $ok) { return @(0, 0, 0, 0) }
  return @(($rect.Right - $rect.Left), ($rect.Bottom - $rect.Top), $rect.Left, $rect.Top)
}

function Invoke-List {
  $rows = New-Object System.Collections.ArrayList
  foreach ($p in Get-Process) {
    try {
      $h = $p.MainWindowHandle
      if ($h -eq 0) { continue }
      $title = $p.MainWindowTitle
      if ([string]::IsNullOrWhiteSpace($title)) { continue }
      $rect = New-Object 'DivvyNative+RECT'
      $ok = [DivvyNative]::GetWindowRect($h, [ref]$rect)
      $w = 0
      $hh = 0
      if ($ok) {
        $w = $rect.Right - $rect.Left
        $hh = $rect.Bottom - $rect.Top
      }
      $minimized = $false
      $visible = $true
      try { $minimized = [DivvyNative]::IsIconic($h) } catch { }
      try { $visible = [DivvyNative]::IsWindowVisible($h) } catch { }
      [void]$rows.Add([pscustomobject]@{
        pid = $p.Id
        hwnd = $h.ToInt64()
        title = $title
        process = $p.ProcessName
        width = $w
        height = $hh
        minimized = [bool]$minimized
        visible = [bool]$visible
      })
    } catch { }
  }
  Write-Result @($rows)
}

function Invoke-Dump {
  $root = Get-Root
  $texts = New-Object System.Collections.ArrayList
  $edits = New-Object System.Collections.ArrayList
  $buttons = New-Object System.Collections.ArrayList
  $stack = New-Object System.Collections.Stack
  [void]$stack.Push($root)
  $count = 0
  while ($stack.Count -gt 0 -and $count -lt $MaxNodes) {
    $el = $stack.Pop()
    $count++
    try {
      $cur = $el.Current
      $ct = $cur.ControlType
      $name = $cur.Name
      if ($null -eq $name) { $name = '' }
      if (($ct -eq [System.Windows.Automation.ControlType]::Text) -or ($ct -eq [System.Windows.Automation.ControlType]::Document)) {
        $value = ''
        try {
          $vp = $el.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
          $value = [string]$vp.Current.Value
        } catch { }
        $line = [string]$name
        if ([string]::IsNullOrWhiteSpace($line) -and -not [string]::IsNullOrWhiteSpace($value)) {
          $line = $value
        }
        if (-not [string]::IsNullOrWhiteSpace($line)) {
          $line = $line.Trim()
          if ($line.Length -gt 4000) {
            $line = $line.Substring($line.Length - 4000)
          }
          [void]$texts.Add($line)
        }
      } elseif ($ct -eq [System.Windows.Automation.ControlType]::Edit) {
        $r = $cur.BoundingRectangle
        [void]$edits.Add([pscustomobject]@{
          automation_id = [string]$cur.AutomationId
          name = [string]$name
          x = [double]$r.X
          y = [double]$r.Y
          w = [double]$r.Width
          h = [double]$r.Height
          focusable = [bool]$cur.IsKeyboardFocusable
          enabled = [bool]$cur.IsEnabled
        })
      } elseif ($ct -eq [System.Windows.Automation.ControlType]::Button) {
        if (-not [string]::IsNullOrWhiteSpace($name)) {
          [void]$buttons.Add($name.Trim())
        }
      }
      $kids = Get-Children $el
      for ($i = $kids.Count - 1; $i -ge 0; $i--) {
        [void]$stack.Push($kids[$i])
      }
    } catch { }
  }
  $title = Get-TopTitle
  $dialogs = @(Collect-OwnedDialogs)
  Write-Result ([pscustomobject]@{
    hwnd = $Hwnd
    title = $title
    texts = @($texts)
    edits = @($edits)
    buttons = @($buttons)
    dialogs = @($dialogs)
  })
}

function Collect-OwnedDialogs {
  $rows = New-Object System.Collections.ArrayList
  $ownerPid = [uint32]0
  try {
    [void][DivvyNative]::GetWindowThreadProcessId([IntPtr]$Hwnd, [ref]$ownerPid)
  } catch { return @() }
  if ($ownerPid -eq 0) { return @() }
  $hwnds = $null
  try { $hwnds = [DivvyNative]::OwnedDialogHwnds([IntPtr]$Hwnd, $ownerPid) } catch { return @() }
  if ($null -eq $hwnds) { return @() }
  foreach ($raw in $hwnds) {
    try {
      $dh = [int64]$raw
      if ($dh -le 0) { continue }
      $sb = New-Object System.Text.StringBuilder 512
      [void][DivvyNative]::GetWindowText([IntPtr]$dh, $sb, 512)
      $dtitle = $sb.ToString()
      $cls = New-Object System.Text.StringBuilder 256
      [void][DivvyNative]::GetClassName([IntPtr]$dh, $cls, 256)
      $dtexts = New-Object System.Collections.ArrayList
      $dbuttons = New-Object System.Collections.ArrayList
      $el = $null
      try { $el = [System.Windows.Automation.AutomationElement]::FromHandle([IntPtr]$dh) } catch { }
      if ($null -ne $el) {
        $stack = New-Object System.Collections.Stack
        [void]$stack.Push($el)
        $count = 0
        while ($stack.Count -gt 0 -and $count -lt 400) {
          $node = $stack.Pop()
          $count++
          try {
            $cur = $node.Current
            $nm = [string]$cur.Name
            if (-not [string]::IsNullOrWhiteSpace($nm)) {
              if ($cur.ControlType -eq [System.Windows.Automation.ControlType]::Button) {
                [void]$dbuttons.Add($nm.Trim())
              } else {
                [void]$dtexts.Add($nm.Trim())
              }
            }
            $kids = Get-Children $node
            for ($i = $kids.Count - 1; $i -ge 0; $i--) {
              [void]$stack.Push($kids[$i])
            }
          } catch { }
        }
      }
      [void]$rows.Add([pscustomobject]@{
        title = $dtitle
        class = $cls.ToString()
        texts = @($dtexts)
        buttons = @($dbuttons)
      })
    } catch { }
  }
  return @($rows)
}

function Find-Input($root) {
  $best = $null
  $bestScore = -1.0
  $stack = New-Object System.Collections.Stack
  [void]$stack.Push($root)
  $count = 0
  while ($stack.Count -gt 0 -and $count -lt $MaxNodes) {
    $el = $stack.Pop()
    $count++
    try {
      $cur = $el.Current
      $ct = $cur.ControlType
      $isEditable = ($ct -eq [System.Windows.Automation.ControlType]::Edit) -or ($ct -eq [System.Windows.Automation.ControlType]::Document)
      if ($isEditable -and $cur.IsKeyboardFocusable -and $cur.IsEnabled) {
        $id = [string]$cur.AutomationId
        $nm = [string]$cur.Name
        $match = $true
        if ($AutomationId -ne '') {
          $match = ($id -eq $AutomationId)
        } elseif ($NameRegex -ne '') {
          $match = ($nm -match $NameRegex)
        }
        if ($match) {
          $r = $cur.BoundingRectangle
          # The chat composer is normally the lowest, widest editable
          # control; a page-level Document sits above it.
          $score = [double]$r.Y + ([double]$r.Width / 10000.0)
          if ($null -eq $best -or $score -gt $bestScore) {
            $best = $el
            $bestScore = $score
          }
        }
      }
      $kids = Get-Children $el
      for ($i = $kids.Count - 1; $i -ge 0; $i--) {
        [void]$stack.Push($kids[$i])
      }
    } catch { }
  }
  return $best
}

function Ensure-Foreground {
  for ($i = 0; $i -lt 3; $i++) {
    try {
      $fg = [DivvyNative]::GetForegroundWindow()
      $fgPid = 0
      $fgThread = [DivvyNative]::GetWindowThreadProcessId($fg, [ref]$fgPid)
      $myThread = [DivvyNative]::GetCurrentThreadId()
      if ($fgThread -ne 0 -and $fgThread -ne $myThread) {
        [void][DivvyNative]::AttachThreadInput($myThread, $fgThread, $true)
      }
      # SW_RESTORE un-maximizes a maximized window, which resized WorkBuddy
      # from 1936x1048 to 1200x800 right before a click whose coordinates had
      # been read from the maximized capture. Only restore when minimized;
      # otherwise SW_SHOW activates the window without changing its bounds.
      if ([DivvyNative]::IsIconic([IntPtr]$Hwnd)) {
        [void][DivvyNative]::ShowWindow([IntPtr]$Hwnd, 9)
      } else {
        [void][DivvyNative]::ShowWindow([IntPtr]$Hwnd, 5)
      }
      # SwitchToThisWindow bypasses the Windows foreground lock that makes a
      # plain SetForegroundWindow fail for a background process.
      [void][DivvyNative]::SwitchToThisWindow([IntPtr]$Hwnd, $true)
      [void][DivvyNative]::SetForegroundWindow([IntPtr]$Hwnd)
      if ($fgThread -ne 0 -and $fgThread -ne $myThread) {
        [void][DivvyNative]::AttachThreadInput($myThread, $fgThread, $false)
      }
    } catch { }
    Start-Sleep -Milliseconds 300
    try {
      $fg = [DivvyNative]::GetForegroundWindow()
      if ($fg -eq [IntPtr]$Hwnd) { return $true }
      if ([DivvyNative]::GetAncestor($fg, 2) -eq [IntPtr]$Hwnd) { return $true }
    } catch { }
  }
  return $false
}

function Find-SendButton($root) {
  # Prefer the lowest matching button: chat composers sit at the bottom and
  # conversation/toolbar actions ("提交" etc.) must not be clicked by mistake.
  $best = $null
  $bestY = $null
  $stack = New-Object System.Collections.Stack
  [void]$stack.Push($root)
  $count = 0
  while ($stack.Count -gt 0 -and $count -lt $MaxNodes) {
    $el = $stack.Pop()
    $count++
    try {
      $cur = $el.Current
      if ($cur.ControlType -eq [System.Windows.Automation.ControlType]::Button) {
        $nm = [string]$cur.Name
        if ($cur.IsEnabled -and -not [string]::IsNullOrWhiteSpace($nm) -and $nm -match $SendButtonRegex) {
          $y = $null
          try { $y = [double]$cur.BoundingRectangle.Y } catch { }
          if ($null -eq $best -or ($null -ne $y -and ($null -eq $bestY -or $y -gt $bestY))) {
            $best = $el
            $bestY = $y
          }
        }
      }
      $kids = Get-Children $el
      for ($i = $kids.Count - 1; $i -ge 0; $i--) {
        [void]$stack.Push($kids[$i])
      }
    } catch { }
  }
  return $best
}

function Invoke-ClickAt([double]$fx, [double]$fy) {
  $b = Get-WindowBounds
  $w = $b[0]
  $h = $b[1]
  $left = $b[2]
  $top = $b[3]
  if ($w -le 0 -or $h -le 0) { return $false }
  $x = [int]($left + $w * $fx)
  $y = [int]($top + $h * $fy)
  [void][DivvyNative]::SetCursorPos($x, $y)
  [DivvyNative]::mouse_event(0x0002, 0, 0, 0, [UIntPtr]::Zero)
  Start-Sleep -Milliseconds 60
  [DivvyNative]::mouse_event(0x0004, 0, 0, 0, [UIntPtr]::Zero)
  Start-Sleep -Milliseconds 200
  return $true
}

function Invoke-ClickXY {
  # A real mouse click lands wherever the window is visible; without bringing
  # it forward another window at the same screen point would swallow it. Do
  # this before reading the bounds so a restored window cannot leave stale
  # coordinates behind.
  if (-not (Ensure-Foreground)) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'could not bring the window to the foreground' })
    return
  }
  $b = Get-WindowBounds
  $w = $b[0]
  $h = $b[1]
  $left = $b[2]
  $top = $b[3]
  if ($w -le 0 -or $h -le 0) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'window has no size' })
    return
  }
  $x = [int]($left + $FromLeft)
  $y = [int]($top + $h - $FromBottom)
  if ($x -lt $left -or $x -ge ($left + $w) -or $y -lt $top -or $y -ge ($top + $h)) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'click point is outside the window' })
    return
  }
  [void][DivvyNative]::SetCursorPos($x, $y)
  [DivvyNative]::mouse_event(0x0002, 0, 0, 0, [UIntPtr]::Zero)
  Start-Sleep -Milliseconds 60
  [DivvyNative]::mouse_event(0x0004, 0, 0, 0, [UIntPtr]::Zero)
  Start-Sleep -Milliseconds 200
  Write-Result ([pscustomobject]@{ ok = $true })
}

function Invoke-Poke {
  # A background click posted straight to the window: no foreground switch and
  # no cursor movement. Some self-drawn apps defer their daily-reward bubble
  # until the page sees a pointer gesture (豆包工作), so a click on an empty
  # corner wakes it without touching any control.
  $b = Get-WindowBounds
  $w = $b[0]
  $h = $b[1]
  $left = $b[2]
  $top = $b[3]
  if ($w -le 0 -or $h -le 0) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'window has no size' })
    return
  }
  $x = [int]($left + $FromLeft)
  $y = [int]($top + $h - $FromBottom)
  $pt = New-Object 'DivvyNative+POINT'
  $pt.X = $x
  $pt.Y = $y
  [void][DivvyNative]::ScreenToClient([IntPtr]$Hwnd, [ref]$pt)
  $lp = [IntPtr]([int64](($pt.Y -shl 16) -bor ($pt.X -band 0xffff)))
  [void][DivvyNative]::PostMessage([IntPtr]$Hwnd, 0x0200, [IntPtr]::Zero, $lp)
  Start-Sleep -Milliseconds 40
  [void][DivvyNative]::PostMessage([IntPtr]$Hwnd, 0x0201, [IntPtr]1, $lp)
  Start-Sleep -Milliseconds 70
  [void][DivvyNative]::PostMessage([IntPtr]$Hwnd, 0x0202, [IntPtr]::Zero, $lp)
  Write-Result ([pscustomobject]@{ ok = $true })
}

function Invoke-Focus {
  $root = Get-Root
  if (-not (Ensure-Foreground)) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'could not bring the window to the foreground' })
    return
  }
  $best = Find-Input $root
  if ($null -eq $best) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'no focusable editable control found' })
    return
  }
  try { $best.SetFocus() } catch { }
  Start-Sleep -Milliseconds 150
  Write-Result ([pscustomobject]@{ ok = $true; automation_id = [string]$best.Current.AutomationId; name = [string]$best.Current.Name })
}

function Invoke-Click {
  $root = Get-Root
  if (-not (Ensure-Foreground)) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'could not bring the window to the foreground' })
    return
  }
  $fx = $ClickX
  $fy = $ClickY
  if ($fx -lt 0) { $fx = 0.5 }
  if ($fy -lt 0) { $fy = 0.88 }
  $ok = Invoke-ClickAt $fx $fy
  Write-Result ([pscustomobject]@{ ok = $ok })
}

function Invoke-Type {
  if (-not (Test-Path -LiteralPath $TextFile)) { throw 'text file missing' }
  $text = [System.IO.File]::ReadAllText($TextFile, [System.Text.Encoding]::UTF8)
  if ([string]::IsNullOrEmpty($text)) { throw 'prompt is empty' }
  $root = Get-Root
  $inputEl = $null
  if ($Strategy -ne 'click') {
    $inputEl = Find-Input $root
  }

  # Preferred path: set the value through UI Automation. This does not need
  # keyboard focus and does not overwrite the user's clipboard.
  $setValue = $false
  if ($null -ne $inputEl) {
    try {
      $vp = $inputEl.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
      if (-not $vp.Current.IsReadOnly) {
        $vp.SetValue($text)
        Start-Sleep -Milliseconds 200
        $now = [string]$vp.Current.Value
        $probe = $text
        if ($probe.Length -gt 24) { $probe = $probe.Substring(0, 24) }
        if ($now -and $now.Contains($probe)) {
          $setValue = $true
        } else {
          # Do not leave a half-written composer behind; fall back cleanly.
          try { $vp.SetValue('') } catch { }
        }
      }
    } catch { }
  }
  if ($setValue) {
    Write-Result ([pscustomobject]@{ ok = $true; focused = $false; set_value = $true; chars = $text.Length })
    return
  }

  # Clipboard fallback: focus (or click) the input and paste, without
  # submitting. Guarded by a real foreground check so a failed activation can
  # never type into another application.
  #
  # Some app windows refuse SetForegroundWindow from a background process even
  # with SwitchToThisWindow. A synthetic click inside the composer is a
  # user-level input event, so it activates the window anyway; retry the
  # foreground check after clicking before giving up.
  if (-not (Ensure-Foreground)) {
    if ($ClickX -ge 0 -and $ClickY -ge 0) {
      [void](Invoke-ClickAt $ClickX $ClickY)
      Start-Sleep -Milliseconds 300
    }
    if (-not (Ensure-Foreground)) {
      Write-Result ([pscustomobject]@{ ok = $false; reason = 'could not bring the window to the foreground; click the app once and retry' })
      return
    }
  }
  $focused = $false
  if ($null -ne $inputEl) {
    try {
      $inputEl.SetFocus()
      $focused = $true
      Start-Sleep -Milliseconds 150
    } catch { }
  }
  if (-not $focused -and $ClickX -ge 0 -and $ClickY -ge 0) {
    $focused = Invoke-ClickAt $ClickX $ClickY
  }
  if (-not $focused) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'no editable input found and click fallback failed' })
    return
  }
  $set = $false
  for ($i = 0; $i -lt 4 -and -not $set; $i++) {
    try {
      [System.Windows.Forms.Clipboard]::SetText($text)
      $set = $true
    } catch {
      Start-Sleep -Milliseconds 200
    }
  }
  if (-not $set) { throw 'clipboard is busy' }
  Start-Sleep -Milliseconds 120
  [System.Windows.Forms.SendKeys]::SendWait('^v')
  Write-Result ([pscustomobject]@{ ok = $true; focused = $true; set_value = $false; chars = $text.Length })
}

function Invoke-Submit {
  $root = Get-Root
  # Prefer the app's own send button; no foreground needed.
  $button = Find-SendButton $root
  if ($null -ne $button) {
    try {
      $ip = $button.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
      $ip.Invoke()
      Write-Result ([pscustomobject]@{ ok = $true; invoked = $true })
      return
    } catch {
      try {
        $legacy = $button.GetCurrentPattern([System.Windows.Automation.LegacyIAccessiblePattern]::Pattern)
        $legacy.DoDefaultAction()
        Write-Result ([pscustomobject]@{ ok = $true; invoked = $true })
        return
      } catch { }
    }
  }
  if ($SubmitKeys -eq '') {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'no send button and no submit keys configured' })
    return
  }
  if (-not (Ensure-Foreground)) {
    if ($ClickX -ge 0 -and $ClickY -ge 0) {
      [void](Invoke-ClickAt $ClickX $ClickY)
      Start-Sleep -Milliseconds 300
    }
    if (-not (Ensure-Foreground)) {
      Write-Result ([pscustomobject]@{ ok = $false; reason = 'could not bring the window to the foreground; click the app once and retry' })
      return
    }
  }
  $inputEl = $null
  if ($Strategy -ne 'click') {
    $inputEl = Find-Input $root
  }
  $focused = $false
  if ($null -ne $inputEl) {
    try {
      $inputEl.SetFocus()
      $focused = $true
      Start-Sleep -Milliseconds 120
    } catch { }
  }
  if (-not $focused -and $ClickX -ge 0 -and $ClickY -ge 0) {
    $focused = Invoke-ClickAt $ClickX $ClickY
  }
  if (-not $focused) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'no editable input found to submit' })
    return
  }
  [System.Windows.Forms.SendKeys]::SendWait($SubmitKeys)
  Write-Result ([pscustomobject]@{ ok = $true; invoked = $false })
}

function Find-NamedControl($root, [string]$pattern) {
  if ([string]::IsNullOrWhiteSpace($pattern)) { return $null }
  $stack = New-Object System.Collections.Stack
  [void]$stack.Push($root)
  $count = 0
  $buttonTypes = @(
    [System.Windows.Automation.ControlType]::Button,
    [System.Windows.Automation.ControlType]::MenuItem,
    [System.Windows.Automation.ControlType]::Hyperlink,
    [System.Windows.Automation.ControlType]::ListItem,
    [System.Windows.Automation.ControlType]::TreeItem,
    [System.Windows.Automation.ControlType]::TabItem,
    [System.Windows.Automation.ControlType]::SplitButton
  )
  while ($stack.Count -gt 0 -and $count -lt $MaxNodes) {
    $el = $stack.Pop()
    $count++
    try {
      $cur = $el.Current
      $nm = [string]$cur.Name
      $aid = [string]$cur.AutomationId
      $match = $false
      if (-not [string]::IsNullOrWhiteSpace($nm) -and $nm -match $pattern) { $match = $true }
      elseif (-not [string]::IsNullOrWhiteSpace($aid) -and $aid -match $pattern) { $match = $true }
      if ($match -and $cur.IsEnabled) {
        if ($buttonTypes -contains $cur.ControlType) { return $el }
        # Some Chromium shells expose clickable Text/Custom nodes.
        try {
          $null = $el.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
          return $el
        } catch { }
      }
      $kids = Get-Children $el
      for ($i = $kids.Count - 1; $i -ge 0; $i--) {
        [void]$stack.Push($kids[$i])
      }
    } catch { }
  }
  return $null
}

function Invoke-ClickName {
  $root = Get-Root
  # InvokePattern and coordinate clicks both work without the window owning
  # the foreground, so no foreground guard here: a refused activation must not
  # block the daily check-in click.
  $el = Find-NamedControl $root $NameRegex
  if ($null -eq $el) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'no control matched name regex' })
    return
  }
  try {
    $ip = $el.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
    $ip.Invoke()
    Write-Result ([pscustomobject]@{ ok = $true; name = [string]$el.Current.Name })
    return
  } catch { }
  try {
    $rect = $el.Current.BoundingRectangle
    if ($rect.Width -gt 0 -and $rect.Height -gt 0) {
      $x = [int]($rect.X + $rect.Width / 2)
      $y = [int]($rect.Y + $rect.Height / 2)
      [void][DivvyNative]::SetCursorPos($x, $y)
      [DivvyNative]::mouse_event(0x0002, 0, 0, 0, [UIntPtr]::Zero)
      Start-Sleep -Milliseconds 60
      [DivvyNative]::mouse_event(0x0004, 0, 0, 0, [UIntPtr]::Zero)
      Write-Result ([pscustomobject]@{ ok = $true; name = [string]$el.Current.Name; clicked = $true })
      return
    }
  } catch { }
  Write-Result ([pscustomobject]@{ ok = $false; reason = 'matched control is not invokable' })
}

function Find-NamedEdit($root, [string]$pattern) {
  $stack = New-Object System.Collections.Stack
  [void]$stack.Push($root)
  $count = 0
  while ($stack.Count -gt 0 -and $count -lt $MaxNodes) {
    $el = $stack.Pop()
    $count++
    try {
      $cur = $el.Current
      $ct = $cur.ControlType
      $isEdit = ($ct -eq [System.Windows.Automation.ControlType]::Edit) -or ($ct -eq [System.Windows.Automation.ControlType]::Document)
      if ($isEdit -and $cur.IsEnabled) {
        $nm = [string]$cur.Name
        $aid = [string]$cur.AutomationId
        $match = [string]::IsNullOrWhiteSpace($pattern)
        if (-not $match) {
          if (-not [string]::IsNullOrWhiteSpace($nm) -and $nm -match $pattern) { $match = $true }
          elseif (-not [string]::IsNullOrWhiteSpace($aid) -and $aid -match $pattern) { $match = $true }
        }
        if ($match) { return $el }
      }
      $kids = Get-Children $el
      for ($i = $kids.Count - 1; $i -ge 0; $i--) {
        [void]$stack.Push($kids[$i])
      }
    } catch { }
  }
  return $null
}

function Invoke-SetEdit {
  $root = Get-Root
  if (-not (Ensure-Foreground)) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'could not bring the window to the foreground' })
    return
  }
  if ([string]::IsNullOrWhiteSpace($TextFile) -or -not (Test-Path -LiteralPath $TextFile)) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'missing text file' })
    return
  }
  $value = [System.IO.File]::ReadAllText($TextFile)
  $el = Find-NamedEdit $root $NameRegex
  if ($null -eq $el) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'no edit control matched' })
    return
  }
  try {
    $vp = $el.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
    if ($vp.Current.IsReadOnly) {
      Write-Result ([pscustomobject]@{ ok = $false; reason = 'edit is read-only' })
      return
    }
    $vp.SetValue($value)
    Write-Result ([pscustomobject]@{ ok = $true; name = [string]$el.Current.Name })
    return
  } catch {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'ValuePattern unavailable' })
  }
}

function Invoke-Probe {
  $root = Get-Root
  $inputEl = Find-Input $root
  $input = $null
  if ($null -ne $inputEl) {
    $vpOk = $false
    $ro = $true
    try {
      $vp = $inputEl.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
      $vpOk = $true
      $ro = [bool]$vp.Current.IsReadOnly
    } catch { }
    $input = [pscustomobject]@{
      automation_id = [string]$inputEl.Current.AutomationId
      name = [string]$inputEl.Current.Name
      value_pattern = $vpOk
      readonly = $ro
    }
  }
  $button = Find-SendButton $root
  $btn = $null
  if ($null -ne $button) {
    $btn = [pscustomobject]@{ name = [string]$button.Current.Name }
  }
  Write-Result ([pscustomobject]@{ hwnd = $Hwnd; input = $input; send_button = $btn })
}

function Test-BitmapFlat($bmp) {
  # True when the bitmap is (nearly) one solid color, i.e. the capture missed
  # the GPU-composited content instead of showing the app.
  $w = $bmp.Width
  $h = $bmp.Height
  if ($w -lt 2 -or $h -lt 2) { return $true }
  $min = 255
  $max = 0
  for ($i = 0; $i -lt 16; $i++) {
    for ($j = 0; $j -lt 16; $j++) {
      $x = [int]($w * ($i + 0.5) / 16)
      $y = [int]($h * ($j + 0.5) / 16)
      if ($x -ge $w) { $x = $w - 1 }
      if ($y -ge $h) { $y = $h - 1 }
      $c = $bmp.GetPixel($x, $y)
      $lum = [int](0.299 * $c.R + 0.587 * $c.G + 0.114 * $c.B)
      if ($lum -lt $min) { $min = $lum }
      if ($lum -gt $max) { $max = $lum }
    }
  }
  return (($max - $min) -lt 10)
}

# Captures the top-level window into a PNG and reports @{ ok; reason; width;
# height; source }. Not the Chromium render child: the image then has the same
# origin and size as ListWindows/ClickXY, so a configured xy offset and an OCR
# box both map 1:1 into it.
function Save-WindowCapture([string]$Path) {
  $target = [IntPtr]$Hwnd
  if ($target -eq [IntPtr]::Zero) { return [pscustomobject]@{ ok = $false; reason = 'window has no native handle' } }
  Add-Type -AssemblyName System.Drawing
  $rect = New-Object DivvyNative+RECT
  [void][DivvyNative]::GetWindowRect($target, [ref]$rect)
  $w = $rect.Right - $rect.Left
  $h = $rect.Bottom - $rect.Top
  if ($w -le 0 -or $h -le 0) { return [pscustomobject]@{ ok = $false; reason = 'window has no size' } }
  $bmp = New-Object System.Drawing.Bitmap($w, $h)
  $gfx = [System.Drawing.Graphics]::FromImage($bmp)
  $hdc = $gfx.GetHdc()
  $ok = $false
  try {
    # PW_RENDERFULLCONTENT (2) makes Chromium render off-screen content too.
    $ok = [DivvyNative]::PrintWindow($target, $hdc, 2)
  } finally {
    $gfx.ReleaseHdc($hdc)
    $gfx.Dispose()
  }
  $source = 'printwindow'
  if ($ok -and (Test-BitmapFlat $bmp)) {
    # GPU-composited Electron surfaces come back blank from PrintWindow. Fall
    # back to a real screen grab of the window rect, which is what the user
    # would see anyway.
    $bmp.Dispose()
    $bmp = $null
    $ok = $false
  }
  if (-not $ok) {
    if (-not (Ensure-Foreground)) {
      return [pscustomobject]@{ ok = $false; reason = 'window could not be captured or brought to front' }
    }
    Start-Sleep -Milliseconds 400
    $bmp = New-Object System.Drawing.Bitmap($w, $h)
    $gfx = [System.Drawing.Graphics]::FromImage($bmp)
    $gfx.CopyFromScreen($rect.Left, $rect.Top, 0, 0, (New-Object System.Drawing.Size($w, $h)))
    $gfx.Dispose()
    $source = 'screen'
  }
  $bmp.Save($Path, [System.Drawing.Imaging.ImageFormat]::Png)
  $bmp.Dispose()
  return [pscustomobject]@{ ok = $true; path = $Path; width = $w; height = $h; source = $source }
}

function Invoke-Screenshot {
  if ([string]::IsNullOrWhiteSpace($OutFile)) {
    Write-Result ([pscustomobject]@{ ok = $false; reason = 'OutFile is required' })
    return
  }
  Write-Result (Save-WindowCapture $OutFile)
}

# Await-WinRT blocks on a WinRT IAsyncOperation<T>; PowerShell 5.1 has no await.
function Await-WinRT($operation, [Type]$resultType) {
  $task = $script:asTaskGeneric.MakeGenericMethod($resultType).Invoke($null, @($operation))
  $task.Wait(-1) | Out-Null
  $task.Result
}

# Read-WindowOCR runs the Windows OCR engine over a window capture and returns
# the text lines with their boxes in capture pixels. The engine splits CJK
# captions into one "word" per glyph, so the box is the union of the glyphs.
function Read-WindowOCR([string]$Path, [int]$Zoom) {
  Add-Type -AssemblyName System.Runtime.WindowsRuntime
  $script:asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1'
  })[0]
  $null = [Windows.Storage.StorageFile, Windows.Storage, ContentType=WindowsRuntime]
  $null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics, ContentType=WindowsRuntime]
  $null = [Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType=WindowsRuntime]
  $null = [Windows.Globalization.Language, Windows.Globalization, ContentType=WindowsRuntime]
  $file = Await-WinRT ([Windows.Storage.StorageFile]::GetFileFromPathAsync($Path)) ([Windows.Storage.StorageFile])
  $stream = Await-WinRT ($file.OpenAsync([Windows.Storage.FileAccessMode]::Read)) ([Windows.Storage.Streams.IRandomAccessStream])
  $decoder = Await-WinRT ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
  $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
  if ($null -eq $engine) {
    # The OCR languages follow the Windows language list; fall back to whichever
    # recognizer is installed so a Chinese UI is still read on an English system.
    $langs = [Windows.Media.Ocr.OcrEngine]::AvailableRecognizerLanguages
    if ($langs.Count -gt 0) { $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage($langs[0]) }
  }
  if ($null -eq $engine) { throw 'no Windows OCR language is installed' }
  # Button captions are ~10px tall: noise to the engine at 1x, a clean line at
  # 3x. The engine caps the image size, so a huge window gets less zoom.
  $maxDim = [Windows.Media.Ocr.OcrEngine]::MaxImageDimension
  while ($Zoom -gt 1 -and ([Math]::Max($decoder.PixelWidth, $decoder.PixelHeight) * $Zoom) -gt $maxDim) { $Zoom-- }
  $transform = New-Object Windows.Graphics.Imaging.BitmapTransform
  $transform.ScaledWidth = [uint32]($decoder.PixelWidth * $Zoom)
  $transform.ScaledHeight = [uint32]($decoder.PixelHeight * $Zoom)
  $transform.InterpolationMode = [Windows.Graphics.Imaging.BitmapInterpolationMode]::Cubic
  $bitmap = Await-WinRT ($decoder.GetSoftwareBitmapAsync(
    [Windows.Graphics.Imaging.BitmapPixelFormat]::Bgra8,
    [Windows.Graphics.Imaging.BitmapAlphaMode]::Premultiplied,
    $transform,
    [Windows.Graphics.Imaging.ExifOrientationMode]::IgnoreExifOrientation,
    [Windows.Graphics.Imaging.ColorManagementMode]::DoNotColorManage)) ([Windows.Graphics.Imaging.SoftwareBitmap])
  try {
    $result = Await-WinRT ($engine.RecognizeAsync($bitmap)) ([Windows.Media.Ocr.OcrResult])
  } finally {
    $bitmap.Dispose()
  }
  $lines = New-Object System.Collections.ArrayList
  foreach ($line in $result.Lines) {
    if ($line.Words.Count -eq 0) { continue }
    $x0 = [double]::MaxValue; $y0 = [double]::MaxValue; $x1 = 0; $y1 = 0
    foreach ($word in $line.Words) {
      $box = $word.BoundingRect
      if ($box.X -lt $x0) { $x0 = $box.X }
      if ($box.Y -lt $y0) { $y0 = $box.Y }
      if (($box.X + $box.Width) -gt $x1) { $x1 = $box.X + $box.Width }
      if (($box.Y + $box.Height) -gt $y1) { $y1 = $box.Y + $box.Height }
    }
    $text = $line.Text.Trim()
    if ($text -eq '') { continue }
    [void]$lines.Add([pscustomobject]@{
      text = $text
      x = [int][Math]::Floor($x0 / $Zoom)
      y = [int][Math]::Floor($y0 / $Zoom)
      w = [int][Math]::Ceiling(($x1 - $x0) / $Zoom)
      h = [int][Math]::Ceiling(($y1 - $y0) / $Zoom)
    })
  }
  return $lines
}

function Invoke-OCR {
  $tmp = [IO.Path]::Combine([IO.Path]::GetTempPath(), ("divvy-ocr-{0}.png" -f [Guid]::NewGuid().ToString('N')))
  try {
    $capture = Save-WindowCapture $tmp
    if (-not $capture.ok) {
      Write-Result ([pscustomobject]@{ ok = $false; reason = $capture.reason })
      return
    }
    $lines = Read-WindowOCR $tmp $Scale
    Write-Result ([pscustomobject]@{ ok = $true; width = $capture.width; height = $capture.height; lines = @($lines) })
  } finally {
    Remove-Item $tmp -ErrorAction SilentlyContinue
  }
}

try {
  switch ($Action) {
    'list' { Invoke-List }
    'dump' { Invoke-Dump }
    'focus' { Invoke-Focus }
    'click' { Invoke-Click }
    'type' { Invoke-Type }
    'submit' { Invoke-Submit }
    'probe' { Invoke-Probe }
    'click-name' { Invoke-ClickName }
    'click-xy' { Invoke-ClickXY }
    'poke' { Invoke-Poke }
    'set-edit' { Invoke-SetEdit }
    'screenshot' { Invoke-Screenshot }
    'ocr' { Invoke-OCR }
    default { throw "unknown action: $Action" }
  }
} catch {
  [Console]::Error.WriteLine($_.Exception.Message)
  exit 1
}
