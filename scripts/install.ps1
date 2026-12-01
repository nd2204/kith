# Install kith on Windows, without admin rights.
#
#   irm https://github.com/nd2204/kith/releases/latest/download/install.ps1 | iex
#   & ([scriptblock]::Create((irm https://github.com/nd2204/kith/releases/latest/download/install.ps1))) -Version v1.2.3
#
# Installs to %LOCALAPPDATA%\Programs\kith (or $env:KITH_INSTALL_DIR) and adds
# it to the user PATH. The SHA-256 of the archive is always checked against
# checksums.txt; the minisign signature of checksums.txt is checked when
# minisign is installed. See docs/PRD.md section 17.3.
param([string]$Version = '')

# Everything runs inside a function so `irm | iex` leaves no variables
# behind, and errors throw instead of `exit`, which would close the shell.
function Install-Kith {
    param([string]$Version)
    # Keep these in step with internal/release.Pinned (a test checks).
    $KithKeyActive = 'RWRxM0Cn1ehqziUbNcVITvluLPRJvW6RLX9zSzUP5yYTNMKdlZmRl5M3'
    $KithKeyBackup = 'RWSoExkbCwrzweuji/ThbtkVZxkP24CZN1NUCMF0yvGdsbSqa29I8kY3'
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $releases = if ($env:KITH_RELEASES_URL) { $env:KITH_RELEASES_URL } else { 'https://github.com/nd2204/kith/releases' }
    if ($Version) {
        if (-not $Version.StartsWith('v')) { $Version = "v$Version" }
        $base = "$releases/download/$Version"
    } else {
        $base = "$releases/latest/download"
    }
    # Only amd64 is built for Windows; Windows on Arm runs it emulated.
    $archive = 'kith_windows_amd64.zip'

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("kith-install-" + [Guid]::NewGuid())
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading $archive from $base"
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$archive" -OutFile (Join-Path $tmp $archive)
        Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile (Join-Path $tmp 'checksums.txt')

        $minisign = Get-Command minisign -ErrorAction SilentlyContinue
        if ($minisign) {
            $sig = 'checksums.txt.minisig'
            Invoke-WebRequest -UseBasicParsing -Uri "$base/$sig" -OutFile (Join-Path $tmp $sig)
            $ok = $false
            foreach ($key in @($KithKeyActive, $KithKeyBackup)) {
                & $minisign.Source -V -q -m (Join-Path $tmp 'checksums.txt') -x (Join-Path $tmp $sig) -P $key *> $null
                if ($LASTEXITCODE -eq 0) { $ok = $true; break }
            }
            if (-not $ok) { throw "kith install: checksums.txt.minisig does not verify with kith's release keys" }
            Write-Host 'Signature of checksums.txt verified'
        } else {
            Write-Host 'minisign not found: checked SHA-256 only. To check the signature too, download'
            Write-Host "checksums.txt and checksums.txt.minisig from $base and run:"
            Write-Host "  minisign -Vm checksums.txt -P $KithKeyActive"
            Write-Host 'or, for a release signed with the backup key:'
            Write-Host "  minisign -Vm checksums.txt -P $KithKeyBackup"
        }

        $want = $null
        foreach ($line in Get-Content (Join-Path $tmp 'checksums.txt')) {
            $parts = $line -split '  ', 2
            if ($parts.Count -eq 2 -and $parts[1] -eq $archive) { $want = $parts[0] }
        }
        if (-not $want) { throw "kith install: checksums.txt does not list $archive" }
        $got = (Get-FileHash -Algorithm SHA256 (Join-Path $tmp $archive)).Hash.ToLowerInvariant()
        if ($got -ne $want.ToLowerInvariant()) {
            throw "kith install: SHA-256 mismatch for ${archive}: got $got, checksums.txt says $want"
        }

        Expand-Archive -Path (Join-Path $tmp $archive) -DestinationPath (Join-Path $tmp 'unpacked')
        $new = Join-Path $tmp 'unpacked\kith.exe'
        if (-not (Test-Path $new)) { throw "kith install: $archive holds no kith.exe" }

        $dir = if ($env:KITH_INSTALL_DIR) { $env:KITH_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\kith' }
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        $exe = Join-Path $dir 'kith.exe'

        # Stop the Agent `kith agent install` registered, so its exe can be
        # replaced; installing the Agent is the job of `kith init` and
        # `kith join`. The task name must match what `kith agent install`
        # registers.
        $task = $null
        if (Get-Command Get-ScheduledTask -ErrorAction SilentlyContinue) {
            $task = Get-ScheduledTask -TaskName 'kith-agent' -ErrorAction SilentlyContinue
        }
        $wasRunning = $task -and $task.State -eq 'Running'
        if ($wasRunning) { Stop-ScheduledTask -InputObject $task }

        # A running exe cannot be overwritten but can be renamed.
        $old = "$exe.old"
        Remove-Item -Force $old -ErrorAction SilentlyContinue
        if (Test-Path $exe) { Move-Item -Force $exe $old }
        Copy-Item $new $exe
        Remove-Item -Force $old -ErrorAction SilentlyContinue

        $installed = 'kith'
        # Read all of the output: stopping the pipeline early (Select-Object
        # -First 1) can cut kith off and leave a failing $LASTEXITCODE.
        try {
            $lines = @(& $exe version)
            if ($lines.Count -gt 0) { $installed = $lines[0] }
        } catch { }
        Write-Host "Installed $installed to $exe"

        if ($task) {
            if ($wasRunning) {
                try {
                    Start-ScheduledTask -InputObject $task
                    Write-Host 'Restarted the kith Agent'
                } catch {
                    Write-Warning 'could not restart the kith Agent; run it again with: Start-ScheduledTask -TaskName kith-agent'
                }
            }
        }

        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $entries = @()
        if ($userPath) { $entries = $userPath -split ';' | Where-Object { $_ } }
        if ($entries -notcontains $dir) {
            [Environment]::SetEnvironmentVariable('Path', (($entries + $dir) -join ';'), 'User')
            Write-Host "Added $dir to your user PATH; open a new terminal to use kith."
        }
        if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }
}

Install-Kith -Version $Version
