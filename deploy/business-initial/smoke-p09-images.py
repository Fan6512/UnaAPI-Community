"""P09 fixed-image synthetic smoke only; no production, payment creation or inference."""
import argparse
import base64
import importlib.util
import json
import pathlib
import re
import secrets
import subprocess
import time
import urllib.error
import urllib.request

SOURCE = "e886330b0b69ed050cb0f51cc3759ef05e52fdd2"


def run(*args):
    return subprocess.check_output(args, text=True, stderr=subprocess.PIPE, timeout=30).strip()


def smoke(business_receipt, console_receipt, output, hostname, source=SOURCE):
    spec = importlib.util.spec_from_file_location("builder", pathlib.Path(__file__).with_name("build-s59-candidate.py"))
    builder = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(builder)
    builder.preflight(hostname)
    assert re.fullmatch(r"[0-9a-f]{40}", source), "SOURCE_COMMIT"
    images = {}
    receipts = [("business", business_receipt)]
    if console_receipt is not None:
        receipts.append(("console", console_receipt))
    for name, path in receipts:
        receipt = json.loads(path.read_text())
        assert receipt["source_commit"] == source and receipt["status"] == "IMAGES_BUILT_IDENTITY_RECORDED_RUNTIME_ACCEPTANCE_NOT_RUN", "RECEIPT_NOT_BUILT"
        records = [x for x in receipt["images"] if x["component"] == name]
        assert len(records) == 1, "COMPONENT_IDENTITY"
        image = records[0]["image_id"]
        assert re.fullmatch(r"sha256:[0-9a-f]{64}", image), "IMAGE_ID"
        actual = json.loads(run("docker", "image", "inspect", image))[0]
        assert actual["Id"] == image and (actual["Os"], actual["Architecture"]) == ("linux", "amd64"), "IMAGE_PLATFORM"
        images[name] = image
    output.mkdir(mode=0o700)
    name = "unaapi-p09-" + secrets.token_hex(6)
    containers, network, private, values = [], None, [], ["Synthetic-P09-password-123!"]
    result = {"source_commit": source, "images": images, "status": "IN_PROGRESS", "checks": {}, "scope": "synthetic memory stores; no persistent SQL, provider, real funds or model calls"}
    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *args, **kwargs): return None
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
    def request(base, path, token=None, data=None, cookie=False):
        headers = {"Origin": "http://console:3000"}
        if token: headers["Cookie" if cookie else "Authorization"] = "una_access=" + token if cookie else "Bearer " + token
        if data is not None: headers["Content-Type"] = "application/json"
        req = urllib.request.Request(base + path, headers=headers, data=json.dumps(data).encode() if data is not None else None)
        try: response = opener.open(req, timeout=5)
        except urllib.error.HTTPError as error: response = error
        with response:
            raw = response.read(1024 * 1024).decode()
            try: body = json.loads(raw)
            except ValueError: body = raw
            return response.status, body
    def start(component, env, mounts=()):
        env_file = output / (component + ".env")
        env_file.write_text("".join(k + "=" + v + "\n" for k, v in env.items()))
        env_file.chmod(0o600); private.append(env_file)
        cid = run("docker", "create", "--name", name + "-" + component, "--label", "unaapi.p09_smoke=" + name, "--network", network, "--network-alias", component, "--cap-drop=ALL", "--security-opt=no-new-privileges:true", "--memory=384m", "--memory-swap=768m", "--env-file", str(env_file), *mounts, images[component])
        assert re.fullmatch(r"[0-9a-f]{64}", cid), "CONTAINER_ID"
        containers.append(cid); run("docker", "start", cid)
        c = json.loads(run("docker", "inspect", cid))[0]
        assert not c["HostConfig"]["PortBindings"], "UNEXPECTED_PUBLIC_PORT"
        port = 8081 if component == "business" else 3000
        return "http://" + next(iter(c["NetworkSettings"]["Networks"].values()))["IPAddress"] + ":" + str(port)
    try:
        network = run("docker", "network", "create", "--internal", "--label", "unaapi.p09_smoke=" + name, name)
        ring = output / "keyring.json"
        ring.write_text(json.dumps({"current_version": "v1", "keys": {"v1": base64.b64encode(secrets.token_bytes(32)).decode()}})); ring.chmod(0o600); private.append(ring)
        env = {"APP_ENV": "development", "AUTH_STORE": "memory", "HTTP_ADDR": ":8081", "BCRYPT_COST": "4", "EMAIL_PROVIDER": "disabled", "EMAIL_VERIFICATION_REQUIRED": "false", "ADMIN_AUTH_ENABLED": "true", "API_KEY_DELIVERY_KEK_FILE": "/run/keyring.json", "ADMIN_CHANNEL_KEYRING_FILE": "/run/keyring.json", "ADMIN_MFA_KEYRING_FILE": "/run/keyring.json"}
        for key in ("JWT_SECRET", "RISK_HMAC_SECRET", "BFF_METADATA_SECRET", "ADMIN_BFF_METADATA_SECRET", "ADMIN_JWT_SECRET", "ADMIN_CHALLENGE_HMAC_SECRET", "ADMIN_RECOVERY_HMAC_SECRET", "AUTH_CODE_SECRET"): env[key] = secrets.token_hex(32)
        values.extend(v for k, v in env.items() if k.endswith("SECRET"))
        api = start("business", env, ("--mount", "type=bind,src=" + str(ring.resolve()) + ",dst=/run/keyring.json,readonly"))
        for _ in range(40):
            try:
                if request(api, "/healthz")[0] == 200: break
            except (OSError, urllib.error.URLError): pass
            assert json.loads(run("docker", "inspect", containers[0]))[0]["State"]["Running"], "BUSINESS_EXITED"
            time.sleep(1)
        else: raise AssertionError("BUSINESS_READINESS_TIMEOUT")
        result["checks"]["business_health"] = "PASS"
        tokens, users = [], []
        for account in ("a", "b"):
            status, body = request(api, "/api/v1/auth/register", data={"email": "p09-" + account + "@example.test", "password": "Synthetic-P09-password-123!"})
            assert status == 201, "SYNTHETIC_REGISTRATION"
            status, body = request(api, "/api/v1/auth/login", data={"email": "p09-" + account + "@example.test", "password": "Synthetic-P09-password-123!"})
            assert status == 200, "SYNTHETIC_LOGIN"
            tokens.append(body["access_token"])
            users.append(body["user"]["id"])
            values.append(body["access_token"])
        paths = ("/api/v1/api-keys", "/api/v1/wallet", "/api/v1/wallet/transactions?limit=5", "/api/v1/wallet/usage?limit=20", "/api/v1/model-status")
        for index, token in enumerate(tokens):
            for path in paths: assert request(api, path, token)[0] == 200, "OWN_READ_ROUTE"
            assert request(api, "/api/v1/admin/channels", token)[0] in (401, 403), "USER_ADMIN_ACCESS"
            _, own_usage = request(api, "/api/v1/wallet/usage", token)
            status, forged_usage = request(api, "/api/v1/wallet/usage?user_id=" + users[1-index], token)
            assert status == 200 and forged_usage == own_usage, "USAGE_OWNER_OVERRIDE"
        assert request(api, "/api/v1/wallet/usage")[0] == 401, "UNAUTH_USAGE"
        result["checks"]["synthetic_own_reads_and_admin_denial"] = "PASS"
        if console_receipt is not None:
            ui = start("console", {"BUSINESS_API_URL": "http://business:8081", "CONSOLE_ORIGIN": "http://console:3000", "BFF_METADATA_SECRET": env["BFF_METADATA_SECRET"], "HOSTNAME": "0.0.0.0", "PORT": "3000"})
            for _ in range(40):
                try:
                    if request(ui, "/api/wallet/usage")[0] == 401: break
                except (OSError, urllib.error.URLError): pass
                time.sleep(1)
            else: raise AssertionError("CONSOLE_READINESS_TIMEOUT")
            assert request(ui, "/api/wallet/usage", tokens[0], cookie=True)[0] == 200, "CONSOLE_USAGE_PROXY"
            assert request(ui, "/api/wallet/usage?user_id=" + users[1], tokens[0], cookie=True)[0] == 400, "CONSOLE_USAGE_OWNER_OVERRIDE"
            status, html = request(ui, "/console/billing", tokens[0], cookie=True)
            assert status == 200 and 'id="recharge"' in html and "模型用量" in html and "账单与充值" in html, "PAYMENT_USAGE_PAGE"
            assert request(ui, "/api/payments/orders", tokens[0], cookie=True)[0] == 200, "ORDER_LIST_PROXY"
            result["checks"].update(console_start="PASS", usage_proxy="PASS", recharge_and_usage_page="PASS", order_list_proxy="PASS")
        result["status"] = "PASS"
    except Exception as error:
        result.update(status="FAIL", error_type=type(error).__name__, error_code=str(error) if isinstance(error, AssertionError) else "RUNTIME_CHECK_ERROR")
        diagnostics = []
        for cid in containers:
            p = subprocess.run(["docker", "logs", "--tail", "30", cid], text=True, capture_output=True, timeout=10)
            text = p.stdout + p.stderr
            for value in values: text = text.replace(value, "[REDACTED]")
            text = re.sub(r"eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+", "[JWT_REDACTED]", text)
            diagnostics.append({"container_id": cid, "log_tail": text[-4000:]})
        result["diagnostics"] = diagnostics
        raise
    finally:
        cleanup_errors = []
        for cid in reversed(containers):
            try: run("docker", "rm", "-f", cid)
            except Exception as error: cleanup_errors.append(type(error).__name__)
        if network:
            try: run("docker", "network", "rm", network)
            except Exception as error: cleanup_errors.append(type(error).__name__)
        for path in private:
            try: path.unlink()
            except OSError as error: cleanup_errors.append(type(error).__name__)
        try:
            remaining = run("docker", "ps", "-aq", "--no-trunc").splitlines()
            networks = run("docker", "network", "ls", "-q", "--no-trunc").splitlines()
            assert not set(containers).intersection(remaining) and network not in networks, "RESOURCE_REMAINS"
        except Exception as error: cleanup_errors.append(type(error).__name__)
        result["cleanup"] = "BLOCKED" if cleanup_errors else "PASS"
        if cleanup_errors:
            result.update(status="FAIL", cleanup_error_types=cleanup_errors)
        (output / "result.json").write_text(json.dumps(result, indent=2) + "\n")
    assert result["cleanup"] == "PASS", "CLEANUP_FAILED"
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--business-receipt", type=pathlib.Path, required=True)
    parser.add_argument("--console-receipt", type=pathlib.Path, help="Omit for Business-only smoke")
    parser.add_argument("--source-commit", default=SOURCE)
    parser.add_argument("--output", type=pathlib.Path, required=True)
    parser.add_argument("--approved-builder-hostname", required=True)
    args = parser.parse_args()
    print(json.dumps(smoke(args.business_receipt, args.console_receipt, args.output, args.approved_builder_hostname, args.source_commit)))
