param([string]$Source='https://github.com/QuantumNous/new-api.git')
$ErrorActionPreference='Stop'
$root=[IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$candidate=Join-Path $root 'vendor-forks/new-api-p2'
$baseline=Join-Path $root 'vendor-forks/new-api-p2-baseline'
if(!(Test-Path -LiteralPath $candidate)){
 & (Join-Path $root 'integrations/new-api/scripts/materialize.ps1') -Destination $candidate -Source $Source
}
$fixture=Get-Content -Raw -LiteralPath (Join-Path $root '.ai/evidence/2026-10-24-p2-1a/baseline-fixture-source.json') | ConvertFrom-Json
if(!(Test-Path -LiteralPath $baseline)){
 & git clone --shared --no-checkout -- $candidate $baseline
 if($LASTEXITCODE -ne 0){throw 'baseline clone failed'}
 & git -C $baseline checkout --detach $fixture.base_commit
 if($LASTEXITCODE -ne 0){throw 'fixed baseline missing'}
}
$identity=(& git -C $baseline rev-parse HEAD).Trim()
if($identity -ne $fixture.base_commit){throw 'baseline identity mismatch'}
foreach($file in $fixture.files){
 $destination=[IO.Path]::GetFullPath((Join-Path $baseline $file.path))
 if(!$destination.StartsWith($baseline+[IO.Path]::DirectorySeparatorChar)){throw 'fixture path escapes baseline'}
 if(!(Test-Path -LiteralPath $destination)){[IO.File]::WriteAllText($destination,$file.source,[Text.UTF8Encoding]::new($false))}
 if((Get-FileHash -Algorithm SHA256 -LiteralPath $destination).Hash.ToLowerInvariant() -ne $file.sha256){throw 'baseline fixture hash mismatch'}
}
