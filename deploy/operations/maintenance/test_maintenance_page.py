"""Offline integrity checks for the approved maintenance page."""
import base64
import hashlib
import pathlib
import re
import unittest

ROOT = pathlib.Path(__file__).resolve().parent
HTML = ROOT / "unaapi-maintenance-503.html"
CONF = ROOT / "unaapi-503-server.inc"
EXPECTED_HTML_SHA256 = "887fb4515c82b8fe25e8c14e36f47a85f614b69e11b95894ef133363582cd7a2"
BRAND_SHA256 = "24d137450cb33aac7aa8bffba44457aa2888b01ac191a2405703b13e5ef31122"
ICON_SHA256 = "6c43760b3a3a7b8e8036490a36d3a23e13d40dfb5b34290c6567cf74c6ba1d53"


class MaintenancePageTests(unittest.TestCase):
    def test_exact_approved_html(self):
        self.assertEqual(hashlib.sha256(HTML.read_bytes()).hexdigest(), EXPECTED_HTML_SHA256)

    def test_approved_embedded_png_assets(self):
        html = HTML.read_text(encoding="utf-8")
        embeds = re.findall(r"data:image/png;base64,([A-Za-z0-9+/=]+)", html)
        digests = [
            hashlib.sha256(base64.b64decode(v, validate=True)).hexdigest()
            for v in embeds
        ]
        self.assertEqual(digests.count(BRAND_SHA256), 1)
        self.assertEqual(digests.count(ICON_SHA256), 2)  # main icon + favicon
        self.assertIn("我们正在维护升级", html)
        self.assertNotIn("<script", html.lower())

    def test_nginx_error_page_preserves_503(self):
        conf = CONF.read_text(encoding="utf-8")
        self.assertRegex(conf, r"(?m)^error_page 503 /__unaapi_maintenance_503_internal__;$")
        self.assertRegex(conf, r"(?m)^location = /__unaapi_maintenance_503_internal__ \{")
        self.assertIn("    internal;", conf)
        self.assertIn("    alias /www/sites/unaapi.com/payment-current/unaapi-maintenance-503.html;", conf)
        self.assertNotIn("proxy_intercept_errors on;", conf)


if __name__ == "__main__":
    unittest.main()
