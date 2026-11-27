param([string]$Go='C:/Temp/una-go/go/bin/go.exe',[ValidateSet('b0','a')][string]$Stage='b0')
$ErrorActionPreference='Stop'
$root=[IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$output=Join-Path $root ".cache/p2b/$Stage"
New-Item -ItemType Directory -Force $output | Out-Null
$env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'
$targets=@(
 @('./internal/billing/ingest','business-ingest.test'),
 @('./internal/billing/ingest/mysqlrepo','business-ingest-mysql.test'),
 @('./internal/newapi','business-newapi.test'),
 @('./internal/billing','business-billing.test'),
 @('./internal/billing/mysqlrepo','business-billing-mysql.test'),
 @('./internal/isolation','business-isolation.test')
)
Push-Location (Join-Path $root 'services/business-api')
try { foreach($target in $targets){ & $Go test -c $target[0] -ldflags '-s -w' -o (Join-Path $output $target[1]); if($LASTEXITCODE -ne 0){throw "compile failed: $($target[0])"} } } finally {Pop-Location}
$artifactNames=@($targets | ForEach-Object { $_[1] })
$artifactNames | ForEach-Object {"$((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $output $_)).Hash.ToLowerInvariant())  $_"} | Set-Content -Encoding ascii (Join-Path $output 'binary.sha256')
if($Stage -eq 'a') {
 $fork=Join-Path $root 'vendor-forks/new-api-p2'
 $head=& git -C $fork rev-parse HEAD
 if($head -ne '4f649944ea9b53fa2130c9c666343bceabcb6240'){throw "unexpected fork HEAD=$head"}
 $dist=Join-Path $fork 'web/dist'
 New-Item -ItemType Directory -Force $dist | Out-Null
 if(!(Test-Path (Join-Path $dist 'index.html'))){[IO.File]::WriteAllText((Join-Path $dist 'index.html'),'UnaAPI server-only fixture')}
 Push-Location $fork
 try {
  & $Go build -ldflags '-s -w' -o (Join-Path $output 'fork46') .
  if($LASTEXITCODE -ne 0){throw 'fork runtime build failed'}
 } finally {Pop-Location}
 $fixture=Join-Path $fork 'relay/helper/p2b_image_quota_test.go'
 if(Test-Path $fixture){throw 'quota fixture path already exists'}
 Copy-Item -LiteralPath (Join-Path $root 'integrations/new-api/fixtures/p2b_image_quota_test.go') -Destination $fixture
 Push-Location $fork
 try {
  & $Go test -c ./relay/helper -ldflags '-s -w' -o (Join-Path $output 'fork-helper.test')
  if($LASTEXITCODE -ne 0){throw 'fork quota fixture compile failed'}
 } finally {Pop-Location; Remove-Item -LiteralPath $fixture}
 $artifactNames+=@('fork-helper.test','fork46')
 $artifactNames | ForEach-Object {"$((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $output $_)).Hash.ToLowerInvariant())  $_"} | Set-Content -Encoding ascii (Join-Path $output 'binary.sha256')
}
