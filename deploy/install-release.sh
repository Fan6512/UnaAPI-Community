#!/usr/bin/env bash
set -Eeuo pipefail

release="${1:?release id is required}"
archive="${2:-/tmp/unaapi-site-${release}.tar.gz}"
config="${3:-/tmp/nginx-unaapi.conf}"

base="${UNAAPI_SITE_ROOT:-/var/www/unaapi}"
release_dir="${base}/releases/${release}"
current="${base}/current"
vhost="${UNAAPI_NGINX_VHOST_PATH:-/etc/nginx/conf.d/unaapi-site.conf}"
backup="${vhost}.bak-${release}"
if [[ -e "${release_dir}" ]]; then
    echo "release already exists: ${release_dir}" >&2
    exit 1
fi

mkdir -p "${release_dir}" "${UNAAPI_NGINX_LOG_DIR:-/var/log/nginx}"
tar -xzf "${archive}" -C "${release_dir}"
test -f "${release_dir}/index.html"
test -d "${release_dir}/brands"
test -d "${release_dir}/legal"
chmod -R u=rwX,go=rX "${release_dir}"

previous_target="$(readlink -f "${current}" 2>/dev/null || true)"
ln -s "${release_dir}" "${current}.next"
mv -Tf "${current}.next" "${current}"

had_vhost=0
if [[ -f "${vhost}" ]]; then
    had_vhost=1
    cp -a "${vhost}" "${backup}"
fi
install -m 0644 "${config}" "${vhost}"

if ! nginx -t; then
    if [[ "${had_vhost}" -eq 1 ]]; then
        mv -f "${backup}" "${vhost}"
    else
        rm -f "${vhost}"
    fi

    if [[ -n "${previous_target}" ]]; then
        ln -s "${previous_target}" "${current}.rollback"
        mv -Tf "${current}.rollback" "${current}"
    else
        rm -f "${current}"
    fi
    exit 1
fi

systemctl reload nginx
echo "deployed ${release_dir}"
