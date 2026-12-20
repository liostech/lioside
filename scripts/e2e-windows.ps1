# End-to-End Windows Packaged Binary GUI & Hang/Freeze Verification
# Extracts the packaged lioside-*-windows-*.zip, launches lioside.exe in two real scenarios
# (fresh launch + ESP32-S3 project workspace), continuously checks Win32 message-loop responsiveness
# via SendMessageTimeout(WM_NULL, SMTO_ABORTIFHUNG) & IsHungAppWindow, sends real keyboard/resize input,
# captures PNG screenshots, and verifies graceful WM_CLOSE shutdown.
#
# Usage: pwsh -File scripts/e2e-windows.ps1 -DistDir dist

param(
    [string]$DistDir = "dist",
    [string]$ArtifactDir = ""
)

$ErrorActionPreference = "Stop"

$RootDir = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$OutDir = Join-Path $RootDir $DistDir
$ArtDir = if ([string]::IsNullOrWhiteSpace($ArtifactDir)) { $OutDir } else { Join-Path $RootDir $ArtifactDir }
$LogPath = Join-Path $ArtDir "e2e-windows.log"
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
New-Item -ItemType Directory -Force -Path $ArtDir | Out-Null

function Write-Log([string]$msg) {
    $line = "[{0}] {1}" -f (Get-Date -Format "HH:mm:ss.fff"), $msg
    Write-Host $line
    Add-Content -Path $LogPath -Value $line
}

Set-Content -Path $LogPath -Value "=== lioside Windows Packaged E2E Run ==="

# Find packaged Windows zip (exclude -update.zip)
$Zip = Get-ChildItem -Path $OutDir -Filter "lioside-*-windows-*.zip" |
    Where-Object { $_.Name -notlike "*-update.zip" } |
    Sort-Object LastWriteTime -Descending |
    Select-Object -First 1

if (-not $Zip) {
    throw "No packaged Windows zip found in $OutDir"
}
Write-Log "Testing packaged zip: $($Zip.FullName) ($([math]::Round($Zip.Length / 1MB, 2)) MB)"

Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName System.Windows.Forms
Add-Type @"
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;
using System.Text;

public static class Win32E2E {
    public delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);

    [DllImport("user32.dll")]
    public static extern bool EnumWindows(EnumWindowsProc lpEnumFunc, IntPtr lParam);

    [DllImport("user32.dll")]
    public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint lpdwProcessId);

    [DllImport("user32.dll")]
    public static extern bool IsWindowVisible(IntPtr hWnd);

    [DllImport("user32.dll")]
    public static extern bool IsHungAppWindow(IntPtr hWnd);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern int GetWindowText(IntPtr hWnd, StringBuilder lpString, int nMaxCount);

    [DllImport("user32.dll", SetLastError = true)]
    public static extern IntPtr SendMessageTimeout(
        IntPtr hWnd, uint Msg, UIntPtr wParam, IntPtr lParam,
        uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);

    [DllImport("user32.dll", SetLastError = true)]
    public static extern bool PostMessage(IntPtr hWnd, uint Msg, UIntPtr wParam, IntPtr lParam);

    [DllImport("user32.dll")]
    public static extern bool SetForegroundWindow(IntPtr hWnd);

    [DllImport("user32.dll")]
    public static extern bool GetWindowRect(IntPtr hWnd, out RECT lpRect);

    [DllImport("user32.dll")]
    public static extern bool MoveWindow(IntPtr hWnd, int X, int Y, int nWidth, int nHeight, bool bRepaint);

    [DllImport("user32.dll")]
    public static extern bool PrintWindow(IntPtr hWnd, IntPtr hdcBlt, uint nFlags);

    [StructLayout(LayoutKind.Sequential)]
    public struct RECT {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }

    public static IntPtr FindMainWindow(uint pid) {
        IntPtr found = IntPtr.Zero;
        EnumWindows((hWnd, lParam) => {
            uint wp = 0;
            GetWindowThreadProcessId(hWnd, out wp);
            if (wp != pid) return true;
            if (!IsWindowVisible(hWnd)) return true;
            RECT r;
            if (GetWindowRect(hWnd, out r) && (r.Right - r.Left) >= 200 && (r.Bottom - r.Top) >= 150) {
                found = hWnd;
                return false;
            }
            return true;
        }, IntPtr.Zero);
        return found;
    }

    public static string WindowTitle(IntPtr hWnd) {
        var sb = new StringBuilder(256);
        GetWindowText(hWnd, sb, sb.Capacity);
        return sb.ToString();
    }

    public static bool PingResponsive(IntPtr hWnd, uint timeoutMs) {
        UIntPtr res;
        // WM_NULL = 0x0000, SMTO_ABORTIFHUNG = 0x0002
        IntPtr ok = SendMessageTimeout(hWnd, 0x0000, UIntPtr.Zero, IntPtr.Zero, 0x0002, timeoutMs, out res);
        return ok != IntPtr.Zero && !IsHungAppWindow(hWnd);
    }

    public static void CloseWindow(IntPtr hWnd) {
        // WM_CLOSE = 0x0010
        PostMessage(hWnd, 0x0010, UIntPtr.Zero, IntPtr.Zero);
    }
}
"@

function Save-WindowScreenshot([IntPtr]$hwnd, [string]$outFile) {
    try {
        $rect = New-Object Win32E2E+RECT
        if (-not [Win32E2E]::GetWindowRect($hwnd, [ref]$rect)) { return }
        $w = [Math]::Max(1, $rect.Right - $rect.Left)
        $h = [Math]::Max(1, $rect.Bottom - $rect.Top)
        $bmp = New-Object System.Drawing.Bitmap($w, $h)
        $gfx = [System.Drawing.Graphics]::FromImage($bmp)
        $hdc = $gfx.GetHdc()
        # PW_RENDERFULLCONTENT = 2 (captures DirectComposition / D3D11 surfaces cleanly)
        $ok = [Win32E2E]::PrintWindow($hwnd, $hdc, 2)
        $gfx.ReleaseHdc($hdc)
        if (-not $ok) {
            $gfx.CopyFromScreen($rect.Left, $rect.Top, 0, 0, $bmp.Size)
        }
        $bmp.Save($outFile, [System.Drawing.Imaging.ImageFormat]::Png)
        $gfx.Dispose()
        $bmp.Dispose()
        Write-Log "Saved screenshot: $outFile (${w}x${h})"
    } catch {
        Write-Log "Screenshot warning: $_"
    }
}

$WorkDir = Join-Path ([System.IO.Path]::GetTempPath()) ("lioside-e2e-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null

try {
    Expand-Archive -Path $Zip.FullName -DestinationPath $WorkDir -Force
    $Exe = Get-ChildItem -Path $WorkDir -Recurse -Filter "lioside.exe" | Select-Object -First 1
    if (-not $Exe) { throw "lioside.exe not found inside extracted zip" }
    $ExeDir = $Exe.DirectoryName
    Write-Log "Extracted executable: $($Exe.FullName)"

    $Dll = Join-Path $ExeDir "liosim_native.dll"
    if (Test-Path $Dll) {
        Write-Log "Found bundled native engine: $Dll ($([math]::Round((Get-Item $Dll).Length / 1MB, 2)) MB)"
    } else {
        Write-Log "Warning: liosim_native.dll not bundled beside lioside.exe (WASM fallback will be used)"
    }

    # 0. Quick CLI flag smoke check (use ProcessStartInfo because lioside.exe is -H=windowsgui)
    $verPsi = New-Object System.Diagnostics.ProcessStartInfo
    $verPsi.FileName = $Exe.FullName
    $verPsi.Arguments = "--version"
    $verPsi.WorkingDirectory = $ExeDir
    $verPsi.UseShellExecute = $false
    $verPsi.RedirectStandardOutput = $true
    $verPsi.RedirectStandardError = $true
    $verProc = [System.Diagnostics.Process]::Start($verPsi)
    $verOut = $verProc.StandardOutput.ReadToEnd().Trim()
    $verErr = $verProc.StandardError.ReadToEnd().Trim()
    if (-not $verProc.WaitForExit(10000)) {
        try { $verProc.Kill($true) } catch {}
        throw "lioside.exe --version timed out after 10s"
    }
    Write-Log "--version exit=$($verProc.ExitCode) output='$verOut' stderr='$verErr'"
    if ($verProc.ExitCode -ne 0 -or $verOut -notlike "lioside *") {
        throw "lioside.exe --version failed (exit=$($verProc.ExitCode), out='$verOut', err='$verErr')"
    }

    function Invoke-GUIScenario([string]$Name, [string[]]$ArgsList, [string]$ScreenshotName, [bool]$SendInteractions) {
        Write-Log "=== Scenario: $Name ==="
        $isoHome = Join-Path $WorkDir ("home-" + $Name)
        New-Item -ItemType Directory -Force -Path $isoHome | Out-Null
        $stdoutFile = Join-Path $WorkDir ("stdout-" + $Name + ".log")
        $stderrFile = Join-Path $WorkDir ("stderr-" + $Name + ".log")

        $psi = New-Object System.Diagnostics.ProcessStartInfo
        $psi.FileName = $Exe.FullName
        $psi.WorkingDirectory = $ExeDir
        if ($ArgsList -and $ArgsList.Count -gt 0) {
            $psi.Arguments = ($ArgsList | ForEach-Object { '"' + $_ + '"' }) -join " "
        }
        $psi.UseShellExecute = $false
        $psi.RedirectStandardOutput = $true
        $psi.RedirectStandardError = $true
        $psi.EnvironmentVariables["USERPROFILE"] = $isoHome
        $psi.EnvironmentVariables["APPDATA"] = (Join-Path $isoHome "AppData\Roaming")
        $psi.EnvironmentVariables["LOCALAPPDATA"] = (Join-Path $isoHome "AppData\Local")

        $proc = [System.Diagnostics.Process]::Start($psi)
        $stdoutTask = $proc.StandardOutput.ReadToEndAsync()
        $stderrTask = $proc.StandardError.ReadToEndAsync()

        try {
            # Wait up to 20s for main visible Win32 window
            $hwnd = [IntPtr]::Zero
            $deadline = (Get-Date).AddSeconds(20)
            while ((Get-Date) -lt $deadline) {
                if ($proc.HasExited) {
                    throw "Scenario '$Name': lioside.exe exited prematurely with code $($proc.ExitCode)"
                }
                $hwnd = [Win32E2E]::FindMainWindow([uint32]$proc.Id)
                if ($hwnd -ne [IntPtr]::Zero) { break }
                Start-Sleep -Milliseconds 200
            }
            if ($hwnd -eq [IntPtr]::Zero) {
                throw "Scenario '$Name': main window never became visible within 20s (possible startup freeze or GPU init hang)"
            }
            $title = [Win32E2E]::WindowTitle($hwnd)
            Write-Log "Window visible: HWND=$hwnd Title='$title'"

            # Let bootstrapAsync & first few GPU frames settle
            Start-Sleep -Milliseconds 1500

            # Continuous Win32 responsiveness & non-hung verification (detects UI thread freezes!)
            $beats = if ($SendInteractions) { 12 } else { 8 }
            for ($i = 1; $i -le $beats; $i++) {
                if ($proc.HasExited) {
                    throw "Scenario '$Name': crashed during heartbeat #$i (exit $($proc.ExitCode))"
                }
                $sw = [System.Diagnostics.Stopwatch]::StartNew()
                $ok = [Win32E2E]::PingResponsive($hwnd, 2500)
                $sw.Stop()
                if (-not $ok) {
                    Save-WindowScreenshot $hwnd (Join-Path $ArtDir "e2e-hung-$Name.png")
                    throw "Scenario '$Name': WINDOW FROZE / NOT RESPONDING on heartbeat #$i (SendMessageTimeout/IsHungAppWindow failed after $($sw.ElapsedMilliseconds)ms)"
                }
                Write-Log "Heartbeat #$i OK ($($sw.ElapsedMilliseconds)ms, CPU=$($proc.TotalProcessorTime.TotalMilliseconds)ms, WS=$([math]::Round($proc.WorkingSet64/1MB,1))MB)"

                if ($SendInteractions) {
                    if ($i -eq 2) {
                        Write-Log "Sending Escape (dismiss auto-opened PIO installer modal if present)..."
                        [void][Win32E2E]::SetForegroundWindow($hwnd)
                        [System.Windows.Forms.SendKeys]::SendWait("{ESC}")
                    } elseif ($i -eq 4) {
                        Write-Log "Resizing window to 1240x780..."
                        [void][Win32E2E]::MoveWindow($hwnd, 40, 40, 1240, 780, $true)
                    } elseif ($i -eq 6) {
                        Write-Log "Sending Ctrl+K (Command Palette)..."
                        [void][Win32E2E]::SetForegroundWindow($hwnd)
                        [System.Windows.Forms.SendKeys]::SendWait("^k")
                    } elseif ($i -eq 8) {
                        Write-Log "Sending Escape (Close Palette)..."
                        [System.Windows.Forms.SendKeys]::SendWait("{ESC}")
                    } elseif ($i -eq 10) {
                        Write-Log "Sending Ctrl+Shift+S (Toggle 2D Simulator)..."
                        [System.Windows.Forms.SendKeys]::SendWait("^+s")
                    }
                } else {
                    if ($i -eq 4) {
                        Save-WindowScreenshot $hwnd (Join-Path $ArtDir "e2e-windows-pio-modal.png")
                        Write-Log "Sending Escape to dismiss PIO installer modal..."
                        [void][Win32E2E]::SetForegroundWindow($hwnd)
                        [System.Windows.Forms.SendKeys]::SendWait("{ESC}")
                    }
                }
                Start-Sleep -Milliseconds 500
            }

            Save-WindowScreenshot $hwnd (Join-Path $ArtDir $ScreenshotName)

            # Graceful shutdown via WM_CLOSE
            Write-Log "Sending WM_CLOSE to HWND=$hwnd..."
            [Win32E2E]::CloseWindow($hwnd)
            if (-not $proc.WaitForExit(8000)) {
                throw "Scenario '$Name': window did not close cleanly within 8s after WM_CLOSE (possible shutdown deadlock)"
            }
            Write-Log "Scenario '$Name' exited cleanly with code $($proc.ExitCode)"
            if ($proc.ExitCode -ne 0) {
                throw "Scenario '$Name': unexpected non-zero exit code $($proc.ExitCode)"
            }
        } finally {
            if (-not $proc.HasExited) {
                try { $proc.Kill($true) } catch {}
                [void]$proc.WaitForExit(3000)
            }
            try {
                if ($stdoutTask.Wait(1000) -and $stdoutTask.Result) {
                    Set-Content -Path $stdoutFile -Value $stdoutTask.Result
                    Write-Log "stdout($Name): $($stdoutTask.Result.Trim())"
                }
                if ($stderrTask.Wait(1000) -and $stderrTask.Result) {
                    Set-Content -Path $stderrFile -Value $stderrTask.Result
                    Write-Log "stderr($Name): $($stderrTask.Result.Trim())"
                }
            } catch {}
        }
    }

    # Scenario 1: Fresh install welcome screen (no project, no PlatformIO)
    Invoke-GUIScenario -Name "welcome" -ArgsList @() -ScreenshotName "e2e-windows-welcome.png" -SendInteractions $false

    # Scenario 2: Open real ESP32-S3 PlatformIO project + interactive keyboard/resize/simulator checks
    $ProjDir = Join-Path $WorkDir "esp32s3-e2e"
    New-Item -ItemType Directory -Force -Path (Join-Path $ProjDir "src") | Out-Null
    Set-Content -Path (Join-Path $ProjDir "platformio.ini") -Value @"
[env:esp32-s3-devkitc-1]
platform = espressif32
board = esp32-s3-devkitc-1
framework = arduino
monitor_speed = 115200
"@
    Set-Content -Path (Join-Path $ProjDir "src\main.cpp") -Value @"
#include <Arduino.h>
void setup() {
  pinMode(4, OUTPUT);
  Serial.begin(115200);
  Serial.println("lioside Windows E2E ready");
}
void loop() {
  digitalWrite(4, HIGH);
  delay(500);
  digitalWrite(4, LOW);
  delay(500);
}
"@
    Invoke-GUIScenario -Name "workspace" -ArgsList @($ProjDir) -ScreenshotName "e2e-windows-workspace.png" -SendInteractions $true

    Write-Log "=== ALL WINDOWS E2E SCENARIOS PASSED ==="
} finally {
    Remove-Item -Recurse -Force -Path $WorkDir -ErrorAction SilentlyContinue
}
