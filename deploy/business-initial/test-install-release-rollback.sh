#!/usr/bin/env bash
set -Eeuo pipefail

# Runs the release failure path with command doubles. It never invokes Docker,
# Nginx, systemd, or uses the real /opt deployment root.
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
bundle=${NEWAPI_BUNDLE:?set NEWAPI_BUNDLE to the pinned NewAPI Git bundle}
installer="$root/deploy/business-initial/install-release.sh"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/unaapi-release-rollback.XXXXXX")
if [[ ${KEEP_TMP:-0} == 1 ]]; then
  trap 'printf "rollback fixture retained at %s\\n" "$tmp"' EXIT
else
  trap 'rm -rf "$tmp"' EXIT
fi

release_root="$tmp/release-root"
fakebin="$tmp/fakebin"
mkdir -p "$release_root/releases/previous/repo/deploy/business-initial" "$release_root/shared/secrets" "$fakebin"
printf 'old release\n' > "$release_root/releases/previous/marker"
printf 'old compose\n' > "$release_root/releases/previous/compose.env"
ln -s "$release_root/releases/previous" "$release_root/current"
before=$(readlink -f "$release_root/current")

cp "$installer" "$tmp/install-release.sh"
sed -i \
  -e "s|^root=/opt/unaapi-business$|root=$release_root|" \
  -e "s|^vhost=/www/server/panel/vhost/nginx/unaapi.com.conf$|vhost=$tmp/nginx.conf|" \
  "$tmp/install-release.sh"
chmod +x "$tmp/install-release.sh"

tar -czf "$tmp/source.tar.gz" -C "$root" deploy integrations
for required in \
  tencent-ses-secret-id tencent-ses-secret-key tencent-ses-from-address \
  tencent-ses-verification-template-id tencent-ses-password-reset-template-id \
  smoke-user-email smoke-user-password; do
  printf 'test-value\n' > "$release_root/shared/secrets/$required"
done
printf 'smoke@example.invalid\n' > "$release_root/shared/secrets/tencent-ses-from-address"
printf '1\n' > "$release_root/shared/secrets/tencent-ses-verification-template-id"
printf '2\n' > "$release_root/shared/secrets/tencent-ses-password-reset-template-id"

cat > "$fakebin/docker" <<'EOF'
#!/usr/bin/env bash
set -Eeuo pipefail
args="$*"
if [[ "$args" == *' config --services'* ]]; then printf 'admin\n'; exit 0; fi
if [[ "$args" == *' exec -T mysql '* ]]; then printf '1\n'; exit 0; fi
if [[ "$args" == *'--profile smoke run --rm smoke'* ]]; then exit 23; fi
if [[ "$args" == *' image inspect '* ]]; then printf 'fake-image\n'; exit 0; fi
if [[ "$1" == ps && "$args" == *'com.docker.compose.project=unaapi-gateway'* ]]; then
  printf 'unaapi-gateway-gateway-1|127.0.0.1:18081->8080/tcp\n'
  exit 0
fi
if [[ "$1" == ps ]]; then
  printf 'unaapi-business-console-1|127.0.0.1:13000->3000/tcp\n'
  printf 'unaapi-business-admin-1|127.0.0.1:14000->3000/tcp\n'
  exit 0
fi
exit 0
EOF
cat > "$fakebin/nginx" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
cat > "$fakebin/systemctl" <<'EOF'
#!/usr/bin/env bash
if [[ "$1" == is-active ]]; then printf 'active\n'; fi
exit 0
EOF
cat > "$fakebin/curl" <<'EOF'
#!/usr/bin/env bash
if [[ "$*" == *'%{http_code}'* ]]; then printf '200'; fi
exit 0
EOF
chmod 755 "$fakebin"/*

real_current=$(readlink -f /opt/unaapi-business/current 2>/dev/null || true)
set +e
PATH="$fakebin:$PATH" "$tmp/install-release.sh" rollback-proof "$tmp/source.tar.gz" \
  0123456789abcdef0123456789abcdef01234567 "$bundle" >"$tmp/run.log" 2>&1
status=$?
set -e
[[ "$status" == 23 ]] || { cat "$tmp/run.log"; echo "expected smoke exit 23, got $status" >&2; exit 1; }
[[ $(readlink -f "$release_root/current") == "$before" ]] || { echo 'current changed after failed smoke' >&2; exit 1; }
[[ -d "$release_root/releases/rollback-proof" ]] || { echo 'failed release evidence was removed' >&2; exit 1; }
grep -Eq '"exit_code"[[:space:]]*:[[:space:]]*23' "$release_root/releases/rollback-proof/evidence/smoke-result.json"
[[ -f "$release_root/releases/rollback-proof/evidence/smoke.log" ]] || { echo 'failed smoke log missing' >&2; exit 1; }
[[ $(readlink -f /opt/unaapi-business/current 2>/dev/null || true) == "$real_current" ]] || {
  echo 'real current changed' >&2
  exit 1
}

printf 'INSTALL_RELEASE_ROLLBACK_PASS status=%s current=%s failed_release=preserved\n' "$status" "$before"
