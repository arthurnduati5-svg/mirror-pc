package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
)

type applyParams struct {
	Zip, SHA, Version string
	App, Data         string // program folder and data folder
	Home, User        string // the Windows user Mirror was installed for
}

func psq(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// applyScript is the PowerShell that installs a verified bundle with the normal installer, waits for Mirror's own
// self-check, and puts the previous program files back if the new version does not pass. It runs as its own scheduled
// task because installing stops the Guardian, which would stop anything started from it.
func applyScript(p applyParams) string {
	return `$ErrorActionPreference = 'Stop'
$zip = ` + psq(p.Zip) + `; $want = ` + psq(p.SHA) + `; $ver = ` + psq(p.Version) + `
$app = ` + psq(p.App) + `; $data = ` + psq(p.Data) + `; $prev = Join-Path $data 'updates\previous'
$res = Join-Path $data 'updates\result.json'
function Done($ok, $err, $rb) {
    $j = @{ ok = [bool]$ok; version = $ver; error = [string]$err; rolled_back = [bool]$rb } | ConvertTo-Json -Compress
    [IO.File]::WriteAllText($res, $j, (New-Object System.Text.UTF8Encoding($false)))
}
function Healthy($needVer) {
    try {
        $sc = Invoke-RestMethod -Uri 'http://127.0.0.1:7778/admin/selfcheck' -TimeoutSec 10
        if ($needVer -and $sc.version -ne $needVer) { return $false }
        foreach ($c in $sc.checks) { if (($c.id -in 'running','worker','programs','startup') -and -not $c.ok) { return $false } }
        return $true
    } catch { return $false }
}
try {
    $bytes = [IO.File]::ReadAllBytes($zip)
    $sha = [Security.Cryptography.SHA256]::Create()
    if (([BitConverter]::ToString($sha.ComputeHash($bytes)) -replace '-', '').ToLower() -ne $want) { throw 'The update file changed after it was checked. Nothing was installed.' }
    Remove-Item $prev -Recurse -Force -ErrorAction SilentlyContinue
    New-Item -ItemType Directory -Force -Path $prev | Out-Null
    Get-ChildItem $app -File | Where-Object { $_.Extension -in '.exe', '.ps1' } | Copy-Item -Destination $prev -Force
    Add-Type -AssemblyName System.IO.Compression
    $m = New-Object IO.MemoryStream(, $bytes); $z = New-Object IO.Compression.ZipArchive($m)
    $r = New-Object IO.StreamReader($z.GetEntry('setup.ps1').Open(), [Text.Encoding]::UTF8); $setup = $r.ReadToEnd(); $r.Close(); $z.Dispose()
    $Bundle = $bytes; $Standard = $false
    $OrigProfile = ` + psq(p.Home) + `; $OrigUser = ` + psq(p.User) + `; $OrigDesktop = Join-Path $OrigProfile 'Desktop'
    $env:MIRROR_NOPAUSE = '1'; $env:MIRROR_UPDATE = '1'
    Invoke-Expression $setup
    if ($global:MirrorInstallOK -ne $true) { throw 'The installer reported a problem.' }
    $good = $false
    for ($i = 0; $i -lt 90; $i++) { if (Healthy $ver) { $good = $true; break }; Start-Sleep -Seconds 3 }
    if (-not $good) { throw 'The new version did not pass its own self-check.' }
    Done $true '' $false
} catch {
    $msg = $_.Exception.Message
    try {
        # The 2-minute watchdog would restart Mirror between stopping it and copying, so switch the tasks off first.
        foreach ($t in 'MirrorGuardian', 'MirrorWorker') { Disable-ScheduledTask -TaskName $t -ErrorAction SilentlyContinue | Out-Null; Stop-ScheduledTask -TaskName $t -ErrorAction SilentlyContinue }
        if (Test-Path $prev) {
            $left = @(Get-ChildItem $prev -File)
            for ($try = 0; $try -lt 10 -and $left.Count -gt 0; $try++) {
                Get-Process -Name 'mirrord*', 'mirror*' -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
                Start-Sleep -Seconds 2
                $still = @()
                foreach ($f in $left) { try { Copy-Item $f.FullName -Destination $app -Force -ErrorAction Stop } catch { $still += $f } }
                $left = $still
            }
            if ($left.Count -gt 0) { throw ('could not copy ' + $left[0].Name) }
        }
        foreach ($t in 'MirrorGuardian', 'MirrorWorker') { Enable-ScheduledTask -TaskName $t -ErrorAction SilentlyContinue | Out-Null }
        Start-ScheduledTask -TaskName 'MirrorGuardian'
        for ($i = 0; $i -lt 40; $i++) { if (Healthy $null) { break }; Start-Sleep -Seconds 3 }
    } catch { $msg = $msg + ' (and putting the old version back also failed: ' + $_.Exception.Message + ')' }
    Done $false $msg $true
}
`
}

func psEncoded(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// launchApply writes the apply script next to the bundle and starts it as a one-off scheduled task (SYSTEM).
func launchApply(st UpdState) error {
	if runtime.GOOS != "windows" {
		return os.ErrInvalid
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home := os.Getenv("MIRROR_USER_HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	sp := filepath.Join(filepath.Dir(st.Staged), "apply.ps1")
	script := applyScript(applyParams{Zip: st.Staged, SHA: st.StagedSHA, Version: st.StagedVer, App: filepath.Dir(exe), Data: dataDir(), Home: home, User: filepath.Base(home)})
	if err := os.WriteFile(sp, []byte("\xef\xbb\xbf"+script), 0o600); err != nil {
		return err
	}
	reg := `$a = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument ` + psq(`-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "`+sp+`"`) + `
$p = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -RunLevel Highest
$s = New-ScheduledTaskSettingsSet -ExecutionTimeLimit (New-TimeSpan -Minutes 30)
Register-ScheduledTask -TaskName 'MirrorUpdate' -Action $a -Principal $p -Settings $s -Force | Out-Null
Start-ScheduledTask -TaskName 'MirrorUpdate'`
	out, err := quietCommand("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", psEncoded(reg)).CombinedOutput()
	if err != nil {
		return &applyErr{string(out), err}
	}
	return nil
}

type applyErr struct {
	out string
	err error
}

func (e *applyErr) Error() string { return e.err.Error() + ": " + truncate(e.out, 200) }
