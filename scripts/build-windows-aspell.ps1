# Build a relocatable Windows Barn from a MinGW Aspell installation.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Prefix,
    [string]$Output = (Join-Path $PSScriptRoot '..\bin\windows-aspell')
)
$ErrorActionPreference = 'Stop'
$prefixPath = (Resolve-Path -LiteralPath $Prefix).Path.Replace('\', '/')
$compiler = Split-Path -Parent (Get-Command gcc.exe).Source
$root = (New-Item -ItemType Directory -Path $Output).FullName
$bin = (New-Item -ItemType Directory -Path (Join-Path $root 'bin')).FullName
$lib = (New-Item -ItemType Directory -Path (Join-Path $root 'lib')).FullName
Copy-Item -LiteralPath "$prefixPath/lib/aspell-0.60" -Destination $lib -Recurse
Copy-Item -LiteralPath "$prefixPath/share/licenses/aspell-en" -Destination $root -Recurse
foreach ($name in 'libaspell-15.dll', 'libintl-8.dll', 'libiconv-2.dll', 'libwinpthread-1.dll', 'libstdc++-6.dll', 'libgcc_s_seh-1.dll') {
    $file = Join-Path "$prefixPath/bin" $name
    if (!(Test-Path -LiteralPath $file)) { $file = Join-Path $compiler $name }
    Copy-Item -LiteralPath $file -Destination $bin
}
$old = $env:CGO_ENABLED, $env:CGO_CFLAGS, $env:CGO_LDFLAGS
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:CGO_ENABLED = '1'
    $env:CGO_CFLAGS = '"-I' + $prefixPath + '/include"'
    $env:CGO_LDFLAGS = '"-L' + $prefixPath + '/lib"'
    $main = go list -f '{{.ImportPath}} {{.Name}}' ./cmd/barn
    if ($LASTEXITCODE -ne 0 -or $main -ne 'github.com/MongooseMoo/barn/cmd/barn main') { throw 'Cannot resolve Barn main package' }
    go build -tags aspell -o "$bin/barn.exe" ./cmd/barn
    if ($LASTEXITCODE -ne 0) { throw 'Barn build failed' }
    Write-Output "$bin\barn.exe"
} finally {
    Pop-Location
    $env:CGO_ENABLED, $env:CGO_CFLAGS, $env:CGO_LDFLAGS = $old
}
