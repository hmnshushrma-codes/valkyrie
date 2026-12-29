# Creates small FAT32 and exFAT virtual disks with diskpart and mounts them,
# for TestOnVolumes and TestTokenFileOnVolumes. Needs an administrator shell
# (GitHub's Windows runners are).
# Usage: volumes-windows.ps1 up|down DIR
# "up" prints VALKYRIE_TEST_VOLUMES=... and appends it to $env:GITHUB_ENV in CI.
# Exits non-zero if a volume cannot be created or is not the expected type.
param(
  [Parameter(Mandatory)][ValidateSet('up', 'down')][string]$Cmd,
  [Parameter(Mandatory)][string]$Dir
)
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force -Path $Dir | Out-Null
$Dir = (Resolve-Path $Dir).Path
$disks = @(
  @{ Fs = 'FAT32'; Vhd = (Join-Path $Dir 'vkfat32.vhdx') },
  @{ Fs = 'exFAT'; Vhd = (Join-Path $Dir 'vkexfat.vhdx') }
)

function Invoke-DiskPart([string]$script) {
  $file = Join-Path $Dir 'diskpart.txt'
  Set-Content -Path $file -Value $script -Encoding ascii
  $out = & diskpart.exe /s $file 2>&1
  if ($LASTEXITCODE -ne 0) { throw "diskpart failed ($LASTEXITCODE):`n$out" }
}

if ($Cmd -eq 'up') {
  $vols = @()
  foreach ($d in $disks) {
    if (Test-Path $d.Vhd) { Remove-Item -Force $d.Vhd }
    $letter = (68..90 | ForEach-Object { [char]$_ } | Where-Object { -not (Test-Path "${_}:\") } | Select-Object -First 1)
    if (-not $letter) { throw 'no free drive letter' }
    Invoke-DiskPart @"
create vdisk file="$($d.Vhd)" maximum=256 type=expandable
select vdisk file="$($d.Vhd)"
attach vdisk
create partition primary
format fs=$($d.Fs) quick label=VK$($d.Fs.ToUpper())
assign letter=$letter
exit
"@
    $got = (Get-Volume -DriveLetter $letter).FileSystem
    if ($got -ne $d.Fs) { throw "volume ${letter}: is '$got', expected '$($d.Fs)'" }
    New-Item -ItemType Directory -Force -Path "${letter}:\vktest" | Out-Null
    $vols += "${letter}:\vktest"
  }
  $line = 'VALKYRIE_TEST_VOLUMES=' + ($vols -join ';')
  Write-Output $line
  if ($env:GITHUB_ENV) { Add-Content -Path $env:GITHUB_ENV -Value $line -Encoding utf8 }
}
else {
  foreach ($d in $disks) {
    if (Test-Path $d.Vhd) {
      try { Invoke-DiskPart "select vdisk file=`"$($d.Vhd)`"`ndetach vdisk`nexit" } catch { Write-Warning $_ }
      Remove-Item -Force $d.Vhd -ErrorAction SilentlyContinue
    }
  }
}
