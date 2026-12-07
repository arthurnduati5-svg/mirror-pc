# Mirror installer. Run from the folder containing mirror.exe and mirrord.exe:
#   Right-click > Run with PowerShell   (no admin needed)
$ErrorActionPreference = 'Stop'
$src  = $PSScriptRoot
$root = Join-Path $env:LOCALAPPDATA 'Mirror'
$bin  = Join-Path $root 'bin'
Write-Host "Installing Mirror to $bin" -ForegroundColor Cyan

# 1. stop a previous copy
Stop-ScheduledTask -TaskName Mirror -ErrorAction SilentlyContinue
& taskkill /T /F /IM mirrord.exe 2>$null | Out-Null
Start-Sleep -Milliseconds 500

# 2. copy program files
New-Item -ItemType Directory -Force $bin | Out-Null
foreach ($f in 'mirror.exe','mirrord.exe') {
  if (-not (Test-Path (Join-Path $src $f))) { throw "$f is missing next to install.ps1" }
  Copy-Item (Join-Path $src $f) $bin -Force
}

# 3. tunnel helper (cloudflared) - outbound-only, no router or firewall changes
$cf = Join-Path $bin 'cloudflared.exe'
if (-not (Get-Command cloudflared -ErrorAction SilentlyContinue) -and -not (Test-Path $cf)) {
  Write-Host "Downloading cloudflared (tunnel helper)..." -ForegroundColor Cyan
  try {
    Invoke-WebRequest 'https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-windows-amd64.exe' -OutFile $cf -UseBasicParsing
    if ((Get-Item $cf).Length -lt 10MB) { Remove-Item $cf -Force; throw 'download too small' }
  } catch {
    Write-Warning "Could not download cloudflared automatically. Install it with:  winget install Cloudflare.cloudflared"
  }
}

# 4. first-time setup (creates secrets and your default work folder)
$mirror = Join-Path $bin 'mirror.exe'
$first = -not (Test-Path (Join-Path $root 'config.json'))
$out = & $mirror init
$out | ForEach-Object { Write-Host $_ }
$link = ($out | Select-String -Pattern 'http://127\.0\.0\.1:\d+/\?t=\w+' | Select-Object -First 1)

# 5. start at logon, restart if it ever crashes, no admin rights
$act = New-ScheduledTaskAction -Execute (Join-Path $bin 'mirrord.exe')
$trg = New-ScheduledTaskTrigger -AtLogOn -User "$env:USERDOMAIN\$env:USERNAME"
$set = New-ScheduledTaskSettingsSet -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) `
        -ExecutionTimeLimit ([TimeSpan]::Zero) -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -MultipleInstances IgnoreNew
$pri = New-ScheduledTaskPrincipal -UserId "$env:USERDOMAIN\$env:USERNAME" -LogonType Interactive -RunLevel Limited
Register-ScheduledTask -TaskName Mirror -Action $act -Trigger $trg -Settings $set -Principal $pri -Force | Out-Null
Start-ScheduledTask -TaskName Mirror

# 6. desktop shortcuts: dashboard, start, and the big red stop button
$desk = [Environment]::GetFolderPath('Desktop')
Set-Content (Join-Path $desk 'Mirror Dashboard.url') "[InternetShortcut]`r`nURL=http://127.0.0.1:7778/`r`n"
$ws = New-Object -ComObject WScript.Shell
function New-Lnk($name, $args2) {
  $s = $ws.CreateShortcut((Join-Path $desk "$name.lnk"))
  $s.TargetPath = 'cmd.exe'; $s.Arguments = "/c $args2"; $s.WindowStyle = 7; $s.Save()
}
New-Lnk 'Mirror - START' 'schtasks /Run /TN Mirror'
New-Lnk 'Mirror - STOP (panic)' 'schtasks /End /TN Mirror & taskkill /T /F /IM mirrord.exe'

Write-Host ""
Write-Host "Mirror is running." -ForegroundColor Green
if ($first -and $link) {
  Write-Host "Opening your dashboard once to sign this browser in (the link below is your admin key; do not share it):"
  Write-Host "  $($link.Matches[0].Value)"
  Start-Sleep -Seconds 2
  Start-Process $link.Matches[0].Value
} else {
  Write-Host "Open the 'Mirror Dashboard' shortcut on your Desktop."
}
Write-Host "Then copy the connector URL from the dashboard into Claude or ChatGPT. See README.md."
