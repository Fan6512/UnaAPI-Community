# UnaAPI branded HTML for Nginx-generated HTTP 503.
# Install inside the active www.unaapi.com server {} only after inspecting the
# current 1Panel/OpenResty vhost and confirming the maintenance fence uses
# Nginx `return 503`. Do not replace the fence, normal routes or P2 receipts.
# Keep proxy_intercept_errors OFF: upstream API JSON errors must not be rewritten.
# No "=": this error_page form retains the original HTTP 503 status code.
error_page 503 /__unaapi_maintenance_503_internal__;
location = /__unaapi_maintenance_503_internal__ {
    internal;
    alias /www/sites/unaapi.com/payment-current/unaapi-maintenance-503.html;
    default_type text/html;
    charset utf-8;
    add_header Cache-Control "no-store, max-age=0" always;
    add_header X-Robots-Tag "noindex, nofollow, noarchive" always;
    add_header X-Content-Type-Options "nosniff" always;
    add_header Retry-After "120" always;
}
