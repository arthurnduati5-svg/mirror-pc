# Removes Mirror. Add -Purge to also delete its settings, audit log and backups.
param([switch]$Purge)
$ErrorActionPreference = 'SilentlyContinue'
Stop-ScheduledTask -TaskName Mirror
& taskkill /T /F /IM mirrord.exe | Out-Null
Unregister-ScheduledTask -TaskName Mirror -Confirm:$false
$desk = [Environment]::GetFolderPath('Desktop')
'Mirror Dashboard.url','Mirror - START.lnk','Mirror - STOP (panic).lnk' | ForEach-Object { Remove-Item (Join-Path $desk $_) -Force }
$root = Join-Path $env:LOCALAPPDATA 'Mirror'
Remove-Item (Join-Path $root 'bin') -Recurse -Force
if ($Purge) { Remove-Item $root -Recurse -Force; Write-Host "Mirror and all its data removed." }
else { Write-Host "Mirror removed. Settings and backups kept in $root (run with -Purge to delete)." }
