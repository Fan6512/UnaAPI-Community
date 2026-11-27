$ErrorActionPreference = 'Stop'
Push-Location (Split-Path $PSScriptRoot -Parent)
try {
  pnpm typecheck:admin
  if ($LASTEXITCODE -ne 0) { throw 'Admin typecheck failed' }
  pnpm test:admin
  if ($LASTEXITCODE -ne 0) { throw 'Admin tests failed' }
  pnpm build:admin
  if ($LASTEXITCODE -ne 0) { throw 'Admin build failed' }
  Push-Location services/business-api
  try {
    go test ./internal/channeladmin ./internal/billing ./internal/billing/channelmirror -count=1
    if ($LASTEXITCODE -ne 0) { throw 'Channel and billing tests failed' }
    go vet ./internal/channeladmin
    if ($LASTEXITCODE -ne 0) { throw 'Channel vet failed' }
  } finally { Pop-Location }
} finally { Pop-Location }
