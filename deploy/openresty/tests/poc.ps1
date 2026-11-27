$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$compose = Join-Path $root 'docker-compose.poc.yml'
$baseURL = 'http://127.0.0.1:18080'
$rawKey = 'sk-una-poc-secret-that-is-long-enough'
$currentSecret = '0123456789abcdef0123456789abcdef'
$previousSecret = 'abcdef0123456789abcdef0123456789'
$userId = '0123456789abcdef0123456789abcdef'
$apiKeyId = 'abcdef0123456789abcdef0123456789'
$currentVersion = 'v2'
$previousVersion = 'v1'

function HmacHex([string]$secret, [string]$value) {
  $h = [Security.Cryptography.HMACSHA256]::new([Text.Encoding]::UTF8.GetBytes($secret))
  try {
    return [Convert]::ToHexString($h.ComputeHash([Text.Encoding]::UTF8.GetBytes($value))).ToLowerInvariant()
  }
  finally {
    $h.Dispose()
  }
}

function Redis([Parameter(ValueFromRemainingArguments = $true)][string[]]$Args) {
  $output = & docker compose -f $compose exec -T redis redis-cli --raw @Args
  if ($LASTEXITCODE -ne 0) {
    throw "redis-cli failed: $Args"
  }
  return (($output | ForEach-Object { [string]$_ }) -join "`n").Trim()
}

function Request([Parameter(ValueFromRemainingArguments = $true)][string[]]$Args) {
  $bodyFile = [IO.Path]::GetTempFileName()
  try {
    $status = & curl.exe --silent --show-error --max-time 5 --output $bodyFile --write-out '%{http_code}' @Args
    $curlExit = $LASTEXITCODE
    $body = [IO.File]::ReadAllText($bodyFile)
    if ($curlExit -ne 0 -and [int]$status -eq 0) {
      throw "curl failed with exit $curlExit for: $Args"
    }
    return [pscustomobject]@{ Status = [int]$status; Body = $body; CurlExit = $curlExit }
  }
  finally {
    Remove-Item -LiteralPath $bodyFile -ErrorAction SilentlyContinue
  }
}

function ExpectStatus([int]$Expected, [Parameter(ValueFromRemainingArguments = $true)][string[]]$Args) {
  $response = Request @Args
  if ($response.Status -ne $Expected) {
    throw "expected HTTP $Expected, got $($response.Status); body=$($response.Body); request=$Args"
  }
  return $response
}

function WaitRedis {
  for ($attempt = 0; $attempt -lt 30; $attempt++) {
    try {
      if ((Redis PING) -eq 'PONG') { return }
    }
    catch { }
    Start-Sleep -Milliseconds 500
  }
  throw 'Redis did not become ready'
}

$currentHash = HmacHex $currentSecret $rawKey
$previousHash = HmacHex $previousSecret $rawKey
$currentLookupKey = "una:{apikey}:lookup:$currentVersion`:$currentHash"
$previousLookupKey = "una:{apikey}:lookup:$previousVersion`:$previousHash"
$lookup = "{`"api_key_id`":`"$apiKeyId`",`"user_id`":`"$userId`",`"status`":`"active`"}"
$authHeader = "Authorization: Bearer $rawKey"
$xAPIKeyHeader = "x-api-key: $rawKey"
$xGoogHeader = "x-goog-api-key: $rawKey"

function SeedHealthyCurrent {
  Redis FLUSHDB | Out-Null
  Redis SET una:gateway_cache:epoch 1 | Out-Null
  Redis SET una:gateway_cache:ready ready | Out-Null
  Redis SET $currentLookupKey $lookup | Out-Null
  Redis HSET "una:user_status:$userId" user_id $userId status active provisioning_status ready version 1 | Out-Null
  Redis HSET "una:wallet_balance:$userId" user_id $userId wallet_id $userId balance 1.0000 freeze_balance 0.0000 version 1 | Out-Null
}

function SeedPreviousOnly {
  Redis FLUSHDB | Out-Null
  Redis SET una:gateway_cache:epoch 1 | Out-Null
  Redis SET una:gateway_cache:ready ready | Out-Null
  Redis SET $previousLookupKey $lookup | Out-Null
  Redis HSET "una:user_status:$userId" user_id $userId status active provisioning_status ready version 1 | Out-Null
  Redis HSET "una:wallet_balance:$userId" user_id $userId wallet_id $userId balance 1.0000 freeze_balance 0.0000 version 1 | Out-Null
}

if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { throw 'docker is required' }
if (-not (Get-Command curl.exe -ErrorAction SilentlyContinue)) { throw 'curl.exe is required' }

docker compose -f $compose up -d --build
if ($LASTEXITCODE -ne 0) { throw 'compose startup failed' }
WaitRedis
SeedHealthyCurrent

# Public routing and all three accepted credential forms.
ExpectStatus 200 "$baseURL/v1/models" -H $authHeader | Out-Null
ExpectStatus 200 "$baseURL/v1/models" -H $xAPIKeyHeader | Out-Null
ExpectStatus 200 "$baseURL/v1/models" -H $xGoogHeader | Out-Null
ExpectStatus 404 "$baseURL/api" -H $authHeader | Out-Null
ExpectStatus 404 "$baseURL/api/log" -H $authHeader | Out-Null
ExpectStatus 404 "$baseURL/health" -H $authHeader | Out-Null

# Query credentials, missing credentials, duplicate headers, and mixed sources fail closed.
ExpectStatus 401 "$baseURL/v1/models?key=$rawKey" -H $authHeader | Out-Null
ExpectStatus 401 "$baseURL/v1/models" | Out-Null
ExpectStatus 401 "$baseURL/v1/models" -H $authHeader -H $xAPIKeyHeader | Out-Null
ExpectStatus 400 "$baseURL/v1/models" -H $authHeader -H $authHeader | Out-Null
ExpectStatus 401 "$baseURL/v1/models" -H $xAPIKeyHeader -H $xAPIKeyHeader | Out-Null

# Public callers cannot forge Una identity headers; upstream also proves alternate
# credential headers were removed and Authorization was normalized.
$identity = ExpectStatus 200 "$baseURL/v1/models" -H $xAPIKeyHeader -H 'X-Una-User-ID: attacker' -H 'X-Una-API-Key-ID: attacker'
if ($identity.Body -notmatch [regex]::Escape("`"user_id`":`"$userId`"")) { throw "user identity header was not overwritten: $($identity.Body)" }
if ($identity.Body -notmatch [regex]::Escape("`"api_key_id`":`"$apiKeyId`"")) { throw "API key identity header was not overwritten: $($identity.Body)" }

# Business denials and damaged derived cache states.
Redis HSET "una:user_status:$userId" status suspended | Out-Null
ExpectStatus 403 "$baseURL/v1/models" -H $authHeader | Out-Null
Redis HSET "una:user_status:$userId" status active | Out-Null
Redis HSET "una:wallet_balance:$userId" balance -0.0000 | Out-Null
ExpectStatus 402 "$baseURL/v1/models" -H $authHeader | Out-Null
Redis HSET "una:wallet_balance:$userId" balance 1.0000 freeze_balance NaN | Out-Null
ExpectStatus 503 "$baseURL/v1/models" -H $authHeader | Out-Null
Redis HSET "una:wallet_balance:$userId" freeze_balance 0.0000 user_id ffffffffffffffffffffffffffffffff | Out-Null
ExpectStatus 503 "$baseURL/v1/models" -H $authHeader | Out-Null
Redis HSET "una:wallet_balance:$userId" user_id $userId | Out-Null
Redis SET $currentLookupKey not-json | Out-Null
ExpectStatus 503 "$baseURL/v1/models" -H $authHeader | Out-Null

# A previous-HMAC hit emits one idempotent migration request but must not create
# a current lookup that MySQL/Business Worker does not own.
SeedPreviousOnly
$oldHit = ExpectStatus 200 "$baseURL/v1/models" -H $authHeader
if ($oldHit.Body -notmatch '"migrated":"1"') { throw "old HMAC hit was not marked: $($oldHit.Body)" }
if ([int](Redis EXISTS $currentLookupKey) -ne 0) { throw 'gateway created current lookup outside Business Worker authority' }
if ([int](Redis XLEN una:hmac_migrations) -ne 1) { throw 'expected one HMAC migration event' }
ExpectStatus 200 "$baseURL/v1/models" -H $authHeader | Out-Null
if ([int](Redis XLEN una:hmac_migrations) -ne 1) { throw 'duplicate HMAC migration event emitted' }

# Wrong-type migration structures fail closed before a marker can suppress a missing event.
SeedPreviousOnly
Redis SET una:hmac_migrations wrong-type | Out-Null
ExpectStatus 503 "$baseURL/v1/models" -H $authHeader | Out-Null
$markerKey = "una:hmac_migration_marker:$apiKeyId`:$currentVersion"
if ([int](Redis EXISTS $markerKey) -ne 0) { throw 'migration marker was written without a stream event' }

# Cached SHA recovers once from SCRIPT FLUSH/NOSCRIPT.
SeedHealthyCurrent
Redis SCRIPT FLUSH | Out-Null
ExpectStatus 200 "$baseURL/v1/models" -H $authHeader | Out-Null

# Redis loss is fail-closed; after restart and reseed the gateway recovers.
docker compose -f $compose stop redis | Out-Null
ExpectStatus 503 "$baseURL/v1/models" -H $authHeader | Out-Null
docker compose -f $compose start redis | Out-Null
WaitRedis
SeedHealthyCurrent
ExpectStatus 200 "$baseURL/v1/models" -H $authHeader | Out-Null

$logs = docker compose -f $compose logs gateway
if ($LASTEXITCODE -ne 0) { throw 'failed to read gateway logs' }
if ($logs -match [regex]::Escape($rawKey)) { throw 'raw API key leaked into gateway logs' }
if ($logs -match [regex]::Escape("key=$rawKey")) { throw 'query API key leaked into gateway logs' }

Write-Host 'PASS: OpenResty credential, routing, migration, NOSCRIPT, Redis outage, and fail-closed PoC checks'
