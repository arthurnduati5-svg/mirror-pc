# Mirror installer (runs elevated when possible). Variables supplied by the launcher:
#   $Bundle (byte[] zip with src/*), $Standard (bool), $OrigUser, $OrigProfile, $OrigDesktop, optional $TestRoot (tests only)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try { [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12 } catch {}
$script:Test = [bool]$TestRoot
$script:Win = ($env:OS -eq 'Windows_NT')

$script:T0 = Get-Date
function Say($m) { Write-Host "  $m" }
function Step($m) { Write-Host ""; Write-Host ("== $m  [" + [int]((Get-Date) - $script:T0).TotalSeconds + "s]") -ForegroundColor Cyan }
# Download with a hard time limit and retries (nothing in this installer can wait forever).
function Get-Web($uri, $out, $limitSec = 180) {
    for ($try = 1; $try -le 3; $try++) {
        $hc = $null
        try {
            Add-Type -AssemblyName System.Net.Http
            $hc = New-Object System.Net.Http.HttpClient
            $hc.Timeout = [TimeSpan]::FromSeconds($limitSec)
            $hc.DefaultRequestHeaders.UserAgent.ParseAdd('Mozilla/5.0 mirror-setup')
            $resp = $hc.GetAsync($uri, [System.Net.Http.HttpCompletionOption]::ResponseHeadersRead).GetAwaiter().GetResult()
            $resp.EnsureSuccessStatusCode() | Out-Null
            $fs = [IO.File]::Create($out)
            try { $resp.Content.CopyToAsync($fs).GetAwaiter().GetResult() } finally { $fs.Close() }
            return $true
        } catch { Say "  download attempt $try failed: $($_.Exception.Message)"; Start-Sleep -Seconds 2 }
        finally { if ($hc) { $hc.Dispose() } }
    }
    return $false
}
function Utf8() { New-Object System.Text.UTF8Encoding($false) }

try {
    Write-Host ""
    Write-Host "  Mirror setup, version 0.7.2" -ForegroundColor Green
    $isAdmin = $false
    if ($script:Win) {
        $id = [Security.Principal.WindowsIdentity]::GetCurrent()
        $isAdmin = ([Security.Principal.WindowsPrincipal]$id).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    }
    $hard = ($isAdmin -and -not $Standard) -or ($script:Test -and -not $Standard)
    if (-not $OrigProfile) { $OrigProfile = $env:USERPROFILE }
    if (-not $OrigUser) { $OrigUser = $env:USERNAME }
    if (-not $OrigDesktop) { $OrigDesktop = Join-Path $OrigProfile 'Desktop' }
    # The account name the start-up tasks run as. Windows must be able to resolve it: when an update runs as SYSTEM,
    # USERDOMAIN is WORKGROUP (not this PC), so try each candidate and keep the first one that resolves.
    $who = $OrigUser
    if ($script:Win) {
        foreach ($cand in @(("$($env:USERDOMAIN)\$OrigUser"), ("$($env:COMPUTERNAME)\$OrigUser"), $OrigUser)) {
            try { $null = (New-Object System.Security.Principal.NTAccount($cand)).Translate([System.Security.Principal.SecurityIdentifier]); $who = $cand; break } catch { }
        }
    }

    if ($script:Test) {
        $app = Join-Path $TestRoot 'ProgramFiles'; $data = Join-Path $TestRoot 'ProgramData'
        if (-not $hard) { $data = Join-Path $TestRoot 'LocalData' }
        $OrigDesktop = Join-Path $TestRoot 'Desktop'
    } elseif ($hard) {
        $app = Join-Path $env:ProgramFiles 'Mirror'; $data = Join-Path $env:ProgramData 'Mirror'
    } else {
        $app = Join-Path $env:LOCALAPPDATA 'Mirror\app'; $data = Join-Path $env:LOCALAPPDATA 'Mirror\data'
    }
    $build = Join-Path $data 'build'
    $logDir = Join-Path $OrigProfile 'MirrorWork'
    try { New-Item -ItemType Directory -Force -Path $logDir | Out-Null; Start-Transcript -Path (Join-Path $logDir 'mirror-install.log') -Force | Out-Null } catch {}
    if ($hard) { Say "Mode: protected (the AI cannot approve its own requests)" } else { Say "Mode: standard (simpler; the AI runs with your normal rights)" }

    function Lock($path, $grants) {
        if (-not $script:Win -or $script:Test) { return }
        & icacls.exe $path /inheritance:r | Out-Null
        foreach ($g in $grants) { & icacls.exe $path /grant:r $g | Out-Null }
    }
    $SYS = '*S-1-5-18:(OI)(CI)F'; $ADM = '*S-1-5-32-544:(OI)(CI)F'; $USR = '*S-1-5-32-545:(OI)(CI)RX'

    # ---- stop a previous install -------------------------------------------------------------
    Step "Preparing"
    if ($script:Win -and -not $script:Test) {
        foreach ($t in 'MirrorGuardian', 'MirrorWorker', 'MirrorStandard') {
            try { Stop-ScheduledTask -TaskName $t -ErrorAction SilentlyContinue } catch {}
        }
    }
    for ($k = 0; $k -lt 5; $k++) {
        $procs = Get-Process -Name 'mirrord*', 'mirror' -ErrorAction SilentlyContinue
        if (-not $procs) { break }
        $procs | Stop-Process -Force -ErrorAction SilentlyContinue
        Start-Sleep -Seconds 1
    }
    New-Item -ItemType Directory -Force -Path $data | Out-Null
    if ($hard) { Lock $data @($SYS, $ADM) }
    if (Test-Path $build) { Remove-Item -Recurse -Force $build -ErrorAction SilentlyContinue }
    New-Item -ItemType Directory -Force -Path $build | Out-Null
    $src = Join-Path $build 'src'; New-Item -ItemType Directory -Force -Path $src | Out-Null
    $stage = Join-Path $build 'out'; New-Item -ItemType Directory -Force -Path $stage | Out-Null

    # ---- unpack the verified source ----------------------------------------------------------
    Add-Type -AssemblyName System.IO.Compression
    $ms = New-Object System.IO.MemoryStream(, $Bundle)
    $zip = New-Object System.IO.Compression.ZipArchive($ms)
    foreach ($e in $zip.Entries) {
        if ($e.FullName -eq 'bin/mirror.exe' -or $e.FullName -eq 'bin/mirrord.exe') {
            $st = $e.Open(); $fs = [IO.File]::Create((Join-Path $stage ($e.FullName.Substring(4)))); $st.CopyTo($fs); $fs.Close(); $st.Close()
            continue
        }
        if ($e.FullName.StartsWith('docs/') -and -not $e.FullName.EndsWith('/')) {
            $dn = $e.FullName.Substring(5)
            if ($dn -notmatch '\.\.' -and $dn -notmatch '[\\/:]') {
                $dd = Join-Path $build 'docs'; New-Item -ItemType Directory -Force -Path $dd | Out-Null
                $st = $e.Open(); $fs = [IO.File]::Create((Join-Path $dd $dn)); $st.CopyTo($fs); $fs.Close(); $st.Close()
            }
            continue
        }
        if (-not $e.FullName.StartsWith('src/') -or $e.FullName.EndsWith('/')) { continue }
        $rel = $e.FullName.Substring(4)
        if ($rel -match '\.\.' -or $rel -match '[\\:]') { throw "unsafe file name in package: $rel" }
        $dest = Join-Path $src $rel
        $dir = Split-Path $dest -Parent
        if (-not (Test-Path $dir)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
        $st = $e.Open(); $fs = [IO.File]::Create($dest); $st.CopyTo($fs); $fs.Close(); $st.Close()
    }
    $zip.Dispose()
    Say "Source unpacked and verified."

    # ---- Go toolchain (only to build; removed afterwards) --------------------------------------
    $prebuilt = $script:Win -and -not $script:Test -and $env:PROCESSOR_ARCHITECTURE -ne 'ARM64' -and (Test-Path (Join-Path $stage 'mirror.exe')) -and (Test-Path (Join-Path $stage 'mirrord.exe'))
    $ext = '.exe'
    if ($prebuilt) { Step "Ready-made program (no build needed)"; Say "Program files verified." }
    else {
    Step "Building (about a minute the first time)"
    $go = $null
    $gc = Get-Command go -ErrorAction SilentlyContinue
    if ($gc) {
        $gv = (& $gc.Source env GOVERSION)
        if ($gv -match 'go1\.(\d+)' -and [int]$Matches[1] -ge 22) { $go = $gc.Source; Say "Using $gv already on this PC." }
    }
    if (-not $go) {
        $arch = 'amd64'; if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { $arch = 'arm64' }
        Say "Downloading the Go compiler (one time, removed afterwards)..."
        $jf = Join-Path $build 'go.json'
        if (-not (Get-Web 'https://go.dev/dl/?mode=json' $jf 60)) { throw 'Could not reach go.dev (no internet?). Nothing was installed.' }
        $j = Get-Content $jf -Raw | ConvertFrom-Json
        $rel = $j | Where-Object { $_.stable } | Select-Object -First 1
        $f = $rel.files | Where-Object { $_.os -eq 'windows' -and $_.arch -eq $arch -and $_.kind -eq 'archive' } | Select-Object -First 1
        if (-not $f) { throw 'Could not find a Go download for this PC.' }
        $gz = Join-Path $build 'go.zip'
        if (-not (Get-Web ("https://go.dev/dl/" + $f.filename) $gz 600)) { throw 'The Go download failed. Nothing was installed.' }
        $h = (Get-FileHash -Algorithm SHA256 $gz).Hash.ToLower()
        if ($h -ne $f.sha256.ToLower()) { throw 'The Go download did not match its published checksum. Nothing was installed.' }
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [IO.Compression.ZipFile]::ExtractToDirectory($gz, (Join-Path $build 'gotool'))
        $go = Join-Path $build 'gotool\go\bin\go.exe'
        Say "Compiler verified ($($rel.version))."
    }
    $env:GOCACHE = Join-Path $build 'cache'; $env:GOPATH = Join-Path $build 'gopath'
    $env:CGO_ENABLED = '0'; $env:GOTOOLCHAIN = 'local'; $env:GOFLAGS = '-trimpath'
    Push-Location $src
    try {
        if ($script:Win) { $env:GOOS = 'windows' } else { Remove-Item Env:GOOS -ErrorAction SilentlyContinue }
        & $go build -ldflags '-s -w' -o (Join-Path $stage "mirror$ext") .
        if ($LASTEXITCODE -ne 0) { throw 'Build failed (mirror).' }
        $gui = '-s -w'; if ($script:Win) { $gui = '-s -w -H=windowsgui' }
        & $go build -ldflags $gui -o (Join-Path $stage "mirrord$ext") .
        if ($LASTEXITCODE -ne 0) { throw 'Build failed (mirrord).' }
    } finally { Pop-Location }
    Say "Built."
    }

    Step "Testing the program on this PC"
    $stOut = Join-Path $build 'selftest.txt'
    $stArgs = @{ FilePath = (Join-Path $stage "mirror$ext"); ArgumentList = @('selftest'); RedirectStandardOutput = $stOut; RedirectStandardError = "$stOut.err"; PassThru = $true }
    if ($script:Win) { $stArgs.WindowStyle = 'Hidden' }
    $sp = Start-Process @stArgs
    $null = $sp.Handle   # keeps the exit code readable after the process ends
    if (-not $sp.WaitForExit(150000)) { try { $sp.Kill() } catch {}; throw 'The self-test did not finish in 150 seconds, so nothing was installed.' }
    $sp.WaitForExit()
    $stText = (Get-Content $stOut -ErrorAction SilentlyContinue) -join "`n"
    $stText -split "`n" | ForEach-Object { Say $_ }
    $stPassed = ($stText -match 'SELFTEST PASSED') -and ($stText -notmatch 'FAILED')
    if (-not $stPassed) { Get-Content "$stOut.err" -ErrorAction SilentlyContinue | ForEach-Object { Say $_ }; throw 'The self-test failed, so nothing was installed.' }

    # ---- install ---------------------------------------------------------------------------------
    Step "Installing"
    New-Item -ItemType Directory -Force -Path $app | Out-Null
    Copy-Item (Join-Path $stage "mirror$ext") (Join-Path $app "mirror$ext") -Force
    Copy-Item (Join-Path $stage "mirrord$ext") (Join-Path $app "mirrord$ext") -Force
    if ($hard) { Lock $app @($SYS, $ADM, $USR) }

    # cloudflared: the free tunnel that lets web AIs reach your PC (outbound only, no open ports)
    $cf = Join-Path $app 'cloudflared.exe'
    if (-not (Test-Path $cf) -and $script:Win) {
        $ca = 'amd64'; if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { $ca = 'arm64' }
        $urls = @(
            "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-windows-$ca.exe",
            "https://github.com/cloudflare/cloudflared/releases/download/2025.11.1/cloudflared-windows-$ca.exe"
        )
        Say "Fetching the Cloudflare tunnel helper..."
        $got = $false
        foreach ($u in $urls) {
            if ($got) { break }
            $tmp = Join-Path $build 'cf.exe'
            if ((Get-Web $u $tmp 240) -and (Get-Item $tmp).Length -gt 5MB) { Copy-Item $tmp $cf -Force; $got = $true }
        }
        if (-not $got) { Say "Could not fetch the tunnel helper. Mirror works on this PC, but web AIs cannot reach it until it is added. Tell Claude what the lines above say." }
    }

    # first-time configuration (kept if it already exists)
    $env:MIRROR_USER_HOME = $OrigProfile
    $linkFile = Join-Path $data 'link.txt'
    $exe = Join-Path $app "mirror$ext"
    if (-not (Test-Path (Join-Path $data 'config.json'))) {
        if ($hard) { & $exe --home $data init --hardened --link-file $linkFile | Out-Null }
        else { & $exe --home $data init --link-file $linkFile | Out-Null }
        if ($LASTEXITCODE -ne 0) { throw 'Mirror could not create its settings.' }
        Remove-Item $linkFile -Force -ErrorAction SilentlyContinue
    } else {
        Say "Existing settings kept."
    }
    $pub = Join-Path $data 'pub'; New-Item -ItemType Directory -Force -Path $pub | Out-Null
    if ($hard) { Lock $pub @($SYS, $ADM, $USR) }
    # The dashboard passcode: created once, never rotated by shortcuts or re-installs.
    $passFile = Join-Path $data 'pass.tmp'
    $passMsg = & $exe --home $data set-passcode --if-unset --file $passFile
    $passcode = $null
    if (Test-Path $passFile) { $passcode = (Get-Content $passFile -Raw).Trim(); Remove-Item $passFile -Force -ErrorAction SilentlyContinue }
    $link = 'http://127.0.0.1:7778/'

    # ---- autostart ------------------------------------------------------------------------------
    $mirrord = Join-Path $app "mirrord$ext"
    $mirrordPath = $mirrord; $exePath = $exe
    if ($script:Win -and -not $script:Test) {
        $set = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -StartWhenAvailable -MultipleInstances IgnoreNew
        # Start at sign-in, and ALSO every 2 minutes: Task Scheduler starts Mirror only if it is not already running
        # (MultipleInstances IgnoreNew), so a crash, a stopped task or a wake-up from hibernate is repaired within minutes.
        $rep = New-ScheduledTaskTrigger -Once -At ((Get-Date).Date) -RepetitionInterval (New-TimeSpan -Minutes 2) -RepetitionDuration (New-TimeSpan -Days 3650)
        $trg = @((New-ScheduledTaskTrigger -AtLogOn -User $who), $rep)
        # Only one mode may own the ports. A leftover task of the other mode used to race the real one at sign-in.
        $old = if ($hard) { @('MirrorStandard', 'Mirror') } else { @('MirrorGuardian', 'MirrorWorker', 'Mirror') }
        foreach ($n in $old) { try { Unregister-ScheduledTask -TaskName $n -Confirm:$false -ErrorAction Stop } catch { } }
        if ($hard) {
            $a1 = New-ScheduledTaskAction -Execute $mirrord -Argument ('--home "' + $data + '"')
            $p1 = New-ScheduledTaskPrincipal -UserId $who -LogonType Interactive -RunLevel Highest
            Register-ScheduledTask -TaskName 'MirrorGuardian' -Action $a1 -Trigger $trg -Principal $p1 -Settings $set -Force | Out-Null
            $a2 = New-ScheduledTaskAction -Execute $mirrord -Argument 'worker'
            $p2 = New-ScheduledTaskPrincipal -UserId $who -LogonType Interactive -RunLevel Limited
            Register-ScheduledTask -TaskName 'MirrorWorker' -Action $a2 -Trigger $trg -Principal $p2 -Settings $set -Force | Out-Null
        } else {
            $a3 = New-ScheduledTaskAction -Execute $mirrord -Argument ('--home "' + $data + '"')
            $p3 = New-ScheduledTaskPrincipal -UserId $who -LogonType Interactive -RunLevel Limited
            Register-ScheduledTask -TaskName 'MirrorStandard' -Action $a3 -Trigger $trg -Principal $p3 -Settings $set -Force | Out-Null
        }
        Say "Mirror will start by itself every time you sign in."
    }

    # shortcuts + uninstaller (plain internet shortcuts: they just open the dashboard, nothing to expire)
    $made = @()
    try {
        $targets = @($OrigDesktop, (Join-Path $OrigProfile 'AppData\Roaming\Microsoft\Windows\Start Menu\Programs'))
        foreach ($d in $targets) {
            try {
                New-Item -ItemType Directory -Force -Path $d | Out-Null
                Remove-Item -Force (Join-Path $d 'Mirror dashboard.lnk') -ErrorAction SilentlyContinue
                [IO.File]::WriteAllText((Join-Path $d 'Mirror dashboard.url'), "[InternetShortcut]`r`nURL=$link`r`n")
                $made += $d
            } catch { Say "Could not create a shortcut in $d : $($_.Exception.Message)" }
        }
    } catch { }
    if ($made.Count -gt 0) { Say "Shortcut 'Mirror dashboard' created on your Desktop and in the Start menu." }
    # a panic button: opens the dashboard and turns AI access off at once
    try {
        [IO.File]::WriteAllText((Join-Path $OrigDesktop 'Pause Mirror.url'), "[InternetShortcut]`r`nURL=${link}#pause`r`n")
        Say "Shortcut 'Pause Mirror' created on your Desktop: one click turns AI access off."
    } catch { Say "Could not create the Pause Mirror shortcut: $($_.Exception.Message)" }

    # the guides travel inside the installer: a fresh copy goes to Documents\Mirror PC on every install
    try {
        $docsDir = Join-Path $OrigProfile 'Documents\Mirror PC'
        if (-not $script:Test) { try { $md = [Environment]::GetFolderPath('MyDocuments'); if ($md -and (Test-Path $md)) { $docsDir = Join-Path $md 'Mirror PC' } } catch {} }
        else { $docsDir = Join-Path $TestRoot 'Documents\Mirror PC' }
        New-Item -ItemType Directory -Force -Path $docsDir | Out-Null
        $nd = 0
        foreach ($f in @(Get-ChildItem -Path (Join-Path $build 'docs') -File -ErrorAction SilentlyContinue)) { Copy-Item -Force $f.FullName (Join-Path $docsDir $f.Name); $nd++ }
        if ($nd -gt 0) { Say "Guides saved in $docsDir ($nd files). Start with 00-START-HERE.md." }
    } catch { Say "Could not save the guides: $($_.Exception.Message)" }
    $un = @'
param([switch]$All)
$ErrorActionPreference = 'SilentlyContinue'
foreach ($t in 'MirrorGuardian','MirrorWorker','MirrorStandard') { Stop-ScheduledTask -TaskName $t; Unregister-ScheduledTask -TaskName $t -Confirm:$false }
Get-Process -Name 'mirrord*','mirror*' | Stop-Process -Force
Remove-Item -Force (Join-Path ([Environment]::GetFolderPath('Desktop')) 'Mirror dashboard.url')
Remove-Item -Force (Join-Path ([Environment]::GetFolderPath('Desktop')) 'Pause Mirror.url')
Remove-Item -Force (Join-Path ([Environment]::GetFolderPath('Programs')) 'Mirror dashboard.url')
'@
    $un += "`r`nif (`$All) { Remove-Item -Recurse -Force '$data' }`r`nRemove-Item -Recurse -Force '$app'`r`nWrite-Host 'Mirror removed.'`r`n"
    [IO.File]::WriteAllText((Join-Path $app 'uninstall.ps1'), $un, (Utf8))

    Remove-Item -Recurse -Force $build -ErrorAction SilentlyContinue

    # ---- start -----------------------------------------------------------------------------------
    Step "Starting"
    if ($script:Test) {
        $env:MIRROR_FOREGROUND = '1'
        Start-Process -FilePath $mirrord -ArgumentList @('--home', $data) -RedirectStandardOutput (Join-Path $TestRoot 'guardian.out') -RedirectStandardError (Join-Path $TestRoot 'guardian.err') | Out-Null
        Start-Sleep -Seconds 1
        if ($hard) {
            $env:MIRROR_WORKER_HOME = Join-Path $TestRoot 'workerhome'
            Start-Process -FilePath $mirrord -ArgumentList @('worker', '--key-file', (Join-Path $pub 'worker.key')) -RedirectStandardOutput (Join-Path $TestRoot 'worker.out') -RedirectStandardError (Join-Path $TestRoot 'worker.err') | Out-Null
        }
    } elseif ($hard) {
        Start-ScheduledTask -TaskName 'MirrorGuardian'
    } else {
        Start-ScheduledTask -TaskName 'MirrorStandard'
    }
    $ok = $false
    for ($i = 0; $i -lt 60; $i++) {
        try { if ((Invoke-WebRequest -UseBasicParsing -Uri 'http://127.0.0.1:7777/healthz' -TimeoutSec 2).Content -eq 'ok') { $ok = $true; break } } catch {}
        Start-Sleep -Milliseconds 500
    }
    if (-not $ok) { throw 'Mirror did not start. Look at the log in the Mirror data folder.' }
    $state = $null
    for ($i = 0; $i -lt 75; $i++) {
        try { $state = Invoke-RestMethod -Uri 'http://127.0.0.1:7778/admin/ping' -TimeoutSec 3 } catch { $state = $null }
        if ($state -and $state.ok -and (-not $hard -or $state.worker_alive) -and ($state.public_url -or $state.tunnel -eq 'none')) { break }
        Start-Sleep -Seconds 1
    }
    if (-not $state) { Say "Mirror is running, but its status page is not answering yet. Open the dashboard shortcut in a minute." }
    elseif ($hard -and -not $state.worker_alive) { Say "The helper is still starting; it will connect in a moment." }
    if ($state) { Say "Status: $($state.tunnel_status)" }

    # ---- self-check: the same checks as the dashboard's Health card ------------------------------
    Step "Checking everything works"
    $sc = $null
    for ($i = 0; $i -lt 20; $i++) {
        try { $sc = Invoke-RestMethod -Uri 'http://127.0.0.1:7778/admin/selfcheck' -TimeoutSec 15 } catch { $sc = $null }
        if ($sc -and $sc.bad -eq 0) { break }
        Start-Sleep -Seconds 3
    }
    if (-not $sc) { Say "Could not run the self-check. Open the dashboard and look at Health on the Overview page." }
    else {
        foreach ($c in $sc.checks) { if ($c.ok) { Say "[ok]  $($c.title)" } else { Write-Host "  [!!]  $($c.title)" -ForegroundColor Yellow; if ($c.fix) { Say "      $($c.fix)" } } }
        if ($sc.bad -eq 0) { Write-Host "  All checks passed." -ForegroundColor Green } else { Write-Host "  $($sc.bad) check(s) need attention. The dashboard's Health card has a Repair button." -ForegroundColor Yellow }
    }

    # ---- done ------------------------------------------------------------------------------------
    Step "Ready"
    $tok = (& $exe --home $data connector-token | Select-Object -First 1)
    $mcp = "http://127.0.0.1:7777/s/$tok/mcp"
    $pending = $false
    if ($state -and $state.public_url) { $mcp = "$($state.public_url)/s/$tok/mcp" }
    elseif (-not $state -or $state.tunnel -ne 'none') { $pending = $true }
    $base = $mcp -replace '/mcp$', ''
    if ($pending) {
        Write-Host ""
        Write-Host "  The internet address is still being created (can take a minute). Open the dashboard and look in Connect: your link appears there." -ForegroundColor Yellow
    }
    Write-Host ""
    Write-Host "  YOUR CONNECTOR (secret, do not share):" -ForegroundColor Yellow
    Write-Host "  $mcp"
    Write-Host ""
    Write-Host "  Claude:   Settings > Connectors > Add custom connector > paste the line above."
    Write-Host "  ChatGPT:  see the steps in the chat; the files it needs are:"
    Write-Host "            Actions schema:  $base/openapi.json"
    Write-Host "            Instructions:    $base/gpt-instructions"
    Write-Host ""
    Write-Host "  Dashboard: the 'Mirror dashboard' shortcut on your Desktop, or open  http://127.0.0.1:7778  (bookmark it)."
    if ($passcode) {
        Write-Host ""
        Write-Host "  YOUR DASHBOARD PASSCODE (write it down; you can change it in Settings):" -ForegroundColor Yellow
        [Console]::WriteLine("  $passcode")   # not Write-Host: keeps the passcode out of the install log
    } else {
        Write-Host "  Your dashboard passcode is unchanged."
    }
    if ($script:Win -and -not $script:Test -and -not $env:MIRROR_UPDATE) { try { Start-Process explorer.exe $link } catch {} }
    if ($script:Test) { Set-Content -Path (Join-Path $TestRoot 'result.txt') -Value "OK`n$mcp`n$passcode" }
    $global:MirrorInstallOK = $true
} catch {
    $global:MirrorInstallOK = $false
    Write-Host ""
    Write-Host "  Setup stopped: $($_.Exception.Message)" -ForegroundColor Red
    Write-Host "  Nothing unsafe was left running. You can paste the command again."
    if ($script:Test) { Set-Content -Path (Join-Path $TestRoot 'result.txt') -Value "FAIL: $($_.Exception.Message)" }
}
try { Stop-Transcript | Out-Null } catch {}
if (-not $script:Test -and $script:Win -and $isAdmin -and -not $env:MIRROR_NOPAUSE) {
    Write-Host ""
    Write-Host "  This window closes by itself in 60 seconds (or press any key)."
    for ($w = 0; $w -lt 600; $w++) { try { if ([Console]::KeyAvailable) { break } } catch {}; Start-Sleep -Milliseconds 100 }
    try { Stop-Transcript | Out-Null } catch {}
}
