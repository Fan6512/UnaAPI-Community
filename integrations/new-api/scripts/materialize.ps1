[CmdletBinding()]
param(
  [Parameter(Mandatory = $true)][string]$Destination,
  [string]$Source = 'https://github.com/QuantumNous/new-api.git'
)
$ErrorActionPreference = 'Stop'
$manifest = Get-Content -Raw -Encoding UTF8 (Join-Path $PSScriptRoot '../manifest.json') | ConvertFrom-Json
$destinationPath = [System.IO.Path]::GetFullPath($Destination)
if (Test-Path -LiteralPath $destinationPath) { throw "Destination already exists: $destinationPath" }
$artifactDir = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../artifacts'))
$artifacts = @($manifest.artifacts)
$diskNames = @(Get-ChildItem -LiteralPath $artifactDir -Force | ForEach-Object Name)
$manifestNames = @($artifacts | ForEach-Object file)
if (@(Compare-Object -ReferenceObject $manifestNames -DifferenceObject $diskNames).Count -ne 0) {
  throw 'artifact directory does not exactly match manifest artifact list'
}
foreach ($artifact in $artifacts) {
  if ([System.IO.Path]::GetFileName($artifact.file) -ne $artifact.file -or $artifact.format -ne 'git-bundle') {
    throw 'invalid fork artifact'
  }
  $artifactPath = Join-Path $artifactDir $artifact.file
  if ((Get-FileHash -Algorithm SHA256 -LiteralPath $artifactPath).Hash.ToLowerInvariant() -ne $artifact.sha256) {
    throw "artifact hash mismatch: $($artifact.file)"
  }
}
& git clone --no-checkout -- $Source $destinationPath
if ($LASTEXITCODE -ne 0) { throw 'git clone failed' }
& git -C $destinationPath cat-file -e "$($manifest.upstream.commit)^{commit}"
if ($LASTEXITCODE -ne 0) { throw 'fixed upstream commit missing from source' }
foreach ($artifact in $artifacts) {
  $artifactPath = Join-Path $artifactDir $artifact.file
  & git -C $destinationPath bundle verify $artifactPath > $null
  if ($LASTEXITCODE -ne 0) { throw 'git bundle verification failed' }
  & git -C $destinationPath fetch --no-tags -- $artifactPath $manifest.fork.commit
  if ($LASTEXITCODE -ne 0) { throw 'git bundle fetch failed' }
}
& git -C $destinationPath checkout --detach $manifest.fork.commit
if ($LASTEXITCODE -ne 0) { throw 'git checkout failed' }
& git -C $destinationPath merge-base --is-ancestor $manifest.upstream.commit HEAD
if ($LASTEXITCODE -ne 0) { throw 'fixed upstream is not an ancestor of fork' }
$head = (& git -C $destinationPath rev-parse HEAD).Trim()
$tree = (& git -C $destinationPath rev-parse 'HEAD^{tree}').Trim()
if ($head -ne $manifest.fork.commit -or $tree -ne $manifest.fork.tree) {
  throw "materialized identity mismatch: HEAD=$head tree=$tree"
}
[pscustomobject]@{
  Destination = $destinationPath
  UpstreamCommit = $manifest.upstream.commit
  ForkCommit = $manifest.fork.commit
  Head = $head
  Tree = $tree
  ArtifactCount = $artifacts.Count
} | ConvertTo-Json
