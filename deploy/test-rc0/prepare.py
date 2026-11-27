"""仅生成临时 CI 合成配置，不读取宿主凭据或生产配置。"""
import hashlib
import json
import os
import pathlib
import secrets
import subprocess
import sys

root = pathlib.Path.cwd()
state = pathlib.Path(os.environ["RUNNER_TEMP"]) / "test-rc0"
assert os.environ.get("GITHUB_ACTIONS") == "true" and sys.platform == "linux"
state.mkdir(mode=0o700, exist_ok=True)
for directory in ("private", "runtime", "evidence"):
    (state / directory).mkdir(mode=0o700, exist_ok=True)
manifest = json.loads((root / "integrations/new-api/manifest.json").read_text())
assert manifest["upstream"]["commit"] == "7c28993f6bd9e92616f3f578212577f8b7c40b45"
assert manifest["fork"]["commit"] == "048a1149f24b498e00e740fa486f5036f18c2ed3"
assert len(manifest["patches"]) == 7
patchdir = root / "integrations/new-api/patches"
assert sorted(p.name for p in patchdir.glob("*.patch")) == sorted(p["file"] for p in manifest["patches"])
for patch in manifest["patches"]:
    assert hashlib.sha256((patchdir / patch["file"]).read_bytes()).hexdigest() == patch["sha256"]

env = {name: os.environ[name] for name in ("MYSQL_IMAGE", "REDIS_IMAGE", "NODE_IMAGE", "BUSINESS_IMAGE", "NEWAPI_IMAGE", "RUNNER_IMAGE")}
if os.environ.get("TEST_RC1") == "true":
    env["GO_ACCEPTANCE_IMAGE"] = os.environ["GO_ACCEPTANCE_IMAGE"]
for name in ("MYSQL_ROOT_PASSWORD", "MYSQL_PASSWORD", "GATEWAY_REDIS_PASSWORD", "DELIVERY_REDIS_PASSWORD", "NEWAPI_REDIS_PASSWORD", "JWT_SECRET", "RISK_HMAC_SECRET", "BFF_METADATA_SECRET", "API_KEY_HMAC_SECRET", "NEWAPI_MACHINE_CREDENTIAL", "NEWAPI_SESSION_SECRET"):
    env[name] = secrets.token_hex(32)
env["NEWAPI_RECOVERY_KEK_B64"] = __import__("base64").b64encode(secrets.token_bytes(32)).decode()
for filename in ("delivery-keyring.json", "admin-channel-keyring.json"):
    path = state / "private" / filename
    path.write_text(json.dumps({"current_version": "rc0-v1", "keys": {"rc0-v1": __import__("base64").b64encode(secrets.token_bytes(32)).decode()}}))
    path.chmod(0o600)
env.update({
    "BUSINESS_MYSQL_DSN": f'una:{env["MYSQL_PASSWORD"]}@tcp(mysql:3306)/unaapi?parseTime=true&multiStatements=true&charset=utf8mb4',
    "NEWAPI_MYSQL_DSN": f'una:{env["MYSQL_PASSWORD"]}@tcp(mysql:3306)/new_api?parseTime=true&charset=utf8mb4',
    "SECRETS_DIR": str(state / "private"), "RUNTIME_DIR": str(state / "runtime"),
    "TEST_USER_PASSWORD": "Rc0" + secrets.token_hex(16) + "Aa1", "NEWAPI_TOKEN_PROTECTIVE_QUOTA": "1000000",
})
for role in ("GATEWAY", "DELIVERY", "NEWAPI"):
    env[f"{role}_REDIS_URL"] = f'redis://default:{env[f"{role}_REDIS_PASSWORD"]}@redis-{role.lower()}:6379/0'
envfile = state / "private/compose.env"
envfile.write_text("".join(f"{key}={value}\n" for key, value in env.items()))
envfile.chmod(0o600)
overlay = {"services": {
    "fake": {"image": env["NODE_IMAGE"], "command": ["node", "/tests/fake.mjs"], "volumes": [f"{root}/deploy/test-rc0:/tests:ro"], "networks": ["poc"]},
    "newapi": {"environment": {"RELAY_TIMEOUT": "2", "RETRY_TIMES": "0", "MEMORY_CACHE_ENABLED": "false"}},
    "business-api": {"environment": {"EMAIL_PROVIDER": "disabled", "WECHAT_LOGIN_ENABLED": "false", "PAYMENT_ENABLED_METHODS": "", "PAYMENT_CHANNELS": ""}},
    "worker": {"environment": {"WALLET_RECONCILE_INTERVAL": "2s", "USER_STATUS_RECONCILE_INTERVAL": "2s"}},
    "runner": {"user": f"{os.getuid()}:{os.getgid()}", "volumes": [f"{root}/deploy/test-rc0:/tests:ro", f"{state}/private/admin-channel-keyring.json:/run/test-channel-keyring.json:ro"]},
}}
if os.environ.get("TEST_BILLING_R1") == "true":
    overlay["services"]["runner"]["volumes"].append(f"{root}/deploy/test-billing-r1:/billing-tests:ro")
    common = {"MYSQL_DSN": env["BUSINESS_MYSQL_DSN"], "NEWAPI_INTERNAL_BASE_URL": "http://newapi:3000",
              "NEWAPI_INTERNAL_MACHINE_CREDENTIAL": env["NEWAPI_MACHINE_CREDENTIAL"]}
    configs = {
        "ingest": {"INGEST_POLL_INTERVAL": "1s", "INGEST_HOLD_RETRY_INTERVAL": "2s", "INGEST_PAGE_SIZE": "2"},
        "settlement": {"SETTLEMENT_POLL_INTERVAL": "1s", "SETTLEMENT_BATCH_SIZE": "1"},
        "reconcile": {"RECONCILE_INTERVAL": "1s", "RECONCILE_INGEST_STALE_AFTER": "2s"},
    }
    for role, config in configs.items():
        overlay["services"][f"billing-{role}"] = {
            "image": env["BUSINESS_IMAGE"], "entrypoint": [f"/usr/local/bin/una-billing-{role}-worker"],
            "environment": {**common, **config}, "networks": ["poc"],
            "depends_on": {"migrate": {"condition": "service_completed_successfully"}},
        }
if os.environ.get("TEST_RC1") == "true":
    overlay["services"]["runner"]["volumes"].append(f"{root}/deploy/test-rc1:/rc1-tests:ro")
    overlay["services"]["runner"]["environment"] = {"MYSQL_DSN": env["BUSINESS_MYSQL_DSN"]}
    # Match E's disposable test databases inside an internal container network; no host port bindings.
    overlay["services"]["mysql-er"] = {"image": env["MYSQL_IMAGE"], "environment": {"MYSQL_ALLOW_EMPTY_PASSWORD": "yes", "MYSQL_ROOT_HOST": "%"}, "command": ["--mysqlx=0"], "networks": ["poc"]}
    overlay["services"]["redis-er"] = {"image": env["REDIS_IMAGE"], "command": ["redis-server", "--save", "", "--appendonly", "no"], "networks": ["poc"]}
    overlay["services"]["go-acceptance"] = {
        "image": env["GO_ACCEPTANCE_IMAGE"], "entrypoint": ["bash", "/source/deploy/test-rc1/go-acceptance.sh"],
        "environment": {"GITHUB_ACTIONS": "true", "GOTOOLCHAIN": "local", "GOMAXPROCS": "2", "TEST_V5": os.environ.get("TEST_V5", "false")},
        "volumes": [f"{root}:/source:ro", f"{state}/private/go-work:/work", f"{state}/private/new-api:/fixed/new-api:ro", f"{state}/private/ordinary-worker:/fixed/ordinary-worker:ro", f"{state}/runtime:/runtime"], "networks": ["poc"],
    }
    if os.environ.get("TEST_V5") == "true":
        # Keep bind-mounted test outputs owned by the runner; never repair with host chown.
        overlay["services"]["go-acceptance"].update(user=f"{os.getuid()}:{os.getgid()}", working_dir="/work")
        overlay["services"]["go-acceptance"]["environment"].update(GOCACHE="/work/.gocache", HOME="/work")
(state / "override.json").write_text(json.dumps(overlay))
identity = {"test_sha": subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip(),
    "runtime_source_sha": "2c1865750d4b42533523d2890409d3a12f98f799" if os.environ.get("TEST_RC1") == "true" else "2ee47e25e9b3274e420bb6e6f95284ca08d72e96", "manifest": manifest,
    "integration_status": "UNAAPI_E_INTEGRATION_BLOCKED", "environment": "GitHub-hosted ubuntu-24.04 ephemeral runner",
    "ports": "none", "network": "internal Docker project network", "production_credentials": "not injected"}
(state / "evidence/source.json").write_text(json.dumps(identity, indent=2))
print("Fixed manifest, seven patch hashes and synthetic configuration prepared")
