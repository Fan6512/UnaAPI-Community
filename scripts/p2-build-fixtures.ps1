param([string]$Go='C:/Temp/una-go/go/bin/go.exe')
$ErrorActionPreference='Stop'
$root=[IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
if(!(Test-Path (Join-Path $root 'vendor-forks/new-api-p2')) -or !(Test-Path (Join-Path $root 'vendor-forks/new-api-p2-baseline'))){& (Join-Path $PSScriptRoot 'p2-prepare-fixtures.ps1')}
$output=Join-Path $root '.cache/p2/bin'
New-Item -ItemType Directory -Force $output | Out-Null
$env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'
$targets=@(
 @('services/business-api','./internal/billing/ingest','business-ingest.test'),
 @('services/business-api','./internal/billing/ingest/mysqlrepo','business-ingest-mysql.test'),
 @('services/business-api','./internal/newapi','business-newapi.test'),
 @('services/business-api','./internal/billing','business-billing.test'),
 @('services/business-api','./internal/isolation','business-isolation.test'),
 @('vendor-forks/new-api-p2','github.com/QuantumNous/new-api/relaykit/dto','fork-dto.test'),
 @('vendor-forks/new-api-p2','./relay/helper','fork-helper.test'),
 @('vendor-forks/new-api-p2','./relay','fork-relay.test'),
 @('vendor-forks/new-api-p2','./relay/channel/openai','fork-openai.test'),
 @('vendor-forks/new-api-p2','./service','fork-service.test'),
 @('vendor-forks/new-api-p2-baseline','github.com/QuantumNous/new-api/relaykit/dto','baseline-dto.test'),
 @('vendor-forks/new-api-p2-baseline','./relay/channel/openai','baseline-openai.test')
)
foreach($target in $targets) {
 Push-Location (Join-Path $root $target[0])
 try { & $Go test -c $target[1] -ldflags '-s -w' -o (Join-Path $output $target[2]); if($LASTEXITCODE -ne 0){throw "compile failed: $($target[1])"} } finally {Pop-Location}
}
# The frontend is not distributed; Go embed still requires its placeholder.
$dist=Join-Path $root 'vendor-forks/new-api-p2/web/dist'
New-Item -ItemType Directory -Force $dist | Out-Null
if(!(Test-Path (Join-Path $dist 'index.html'))){[IO.File]::WriteAllText((Join-Path $dist 'index.html'),'UnaAPI server-only fixture')}
Push-Location (Join-Path $root 'vendor-forks/new-api-p2')
try {& $Go build -ldflags '-s -w' -o (Join-Path $output 'fork46') .; if($LASTEXITCODE -ne 0){throw 'fork build failed'}} finally {Pop-Location}
Get-ChildItem -File $output | Where-Object Name -ne binary.sha256 | ForEach-Object {"$((Get-FileHash -Algorithm SHA256 -LiteralPath $_.FullName).Hash.ToLowerInvariant())  $($_.Name)"} | Set-Content -Encoding ascii (Join-Path $output 'binary.sha256')
