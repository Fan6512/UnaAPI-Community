"""只读核对 Compose 合并结果；不连接 Docker，不启动或修改任何服务。"""
import argparse
import json
from pathlib import Path, PurePosixPath


OVERRIDE = Path(__file__).with_name("s59-images.override.json")
BILLING = {
    "billing-ingest": "/usr/local/bin/una-billing-ingest-worker",
    "billing-settlement": "/usr/local/bin/una-billing-settlement-worker",
    "billing-reconcile": "/usr/local/bin/una-billing-reconcile-worker",
}


def validate(config, billing=False):
    expected = json.loads(OVERRIDE.read_text(encoding="utf-8"))["services"]
    if billing:
        for name, entrypoint in BILLING.items():
            expected[name] = dict(expected["worker"], entrypoint=[entrypoint])
    services = config["services"]
    if not isinstance(services, dict):
        raise ValueError("SERVICES_NOT_RESOLVED")
    for name, contract in expected.items():
        actual = services.get(name)
        if not isinstance(actual, dict) or not actual:
            raise ValueError("SERVICE_MISSING:" + name)
        for field in ("image", "platform", "pull_policy", "entrypoint", "command"):
            if actual.get(field) != contract[field]:
                raise ValueError("SERVICE_CONTRACT_MISMATCH:" + name + ":" + field)
        if "build" in actual:
            raise ValueError("UNEXPECTED_BUILD:" + name)
        env = actual.get("environment", {})
        if not isinstance(env, dict):
            raise ValueError("ENVIRONMENT_NOT_RESOLVED:" + name)
        if name != "business-api" and "CHANNEL_ADOPTION_NEWAPI_SCHEMA" in env:
            raise ValueError("ADOPTION_ENV_SCOPE:" + name)
        for key, value in contract.get("environment", {}).items():
            if env.get(key) != value:
                raise ValueError("ENVIRONMENT_CONTRACT_MISMATCH:" + name + ":" + key)
        # 只比较容器内目标，不输出宿主路径；保留已有 secret/data 挂载。
        protected = [PurePosixPath("/app")] if name == "admin" else [PurePosixPath(contract["entrypoint"][0])]
        mounts = list(actual.get("volumes", []))
        # configs/secrets 的显式绝对 target 同样可以遮住镜像文件。
        for kind in ("configs", "secrets"):
            for item in actual.get(kind, []):
                if isinstance(item, dict) and isinstance(item.get("target"), str) and item["target"].startswith("/"):
                    mounts.append(item)
        mounts.extend({"target": target.split(":", 1)[0]} for target in actual.get("tmpfs", []) if isinstance(target, str))
        for mount in mounts:
            if not isinstance(mount, dict) or not isinstance(mount.get("target"), str):
                raise ValueError("VOLUME_NOT_RESOLVED:" + name)
            target = PurePosixPath(mount["target"])
            if not target.is_absolute() or ".." in target.parts:
                raise ValueError("VOLUME_TARGET_INVALID:" + name)
            if any(target == path or target in path.parents or path in target.parents for path in protected):
                raise ValueError("IMAGE_CONTENT_SHADOWED:" + name)
    # 这是静态核验，不把 config 存在或通过误报为启动/连接成功。
    return {"status": "STATIC_CONFIG_PASS", "services": list(expected), "runtime": "NOT_RUN"}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("config", type=Path, help="受限位置保存的 compose config --format json；禁止上传原文")
    parser.add_argument("--billing", action="store_true", help="仅额外核验三个 Billing 配置，不授予启动权限")
    args = parser.parse_args()
    try:
        print(json.dumps(validate(json.loads(args.config.read_text(encoding="utf-8")), args.billing)))
    except ValueError as error:
        code = str(error) if not isinstance(error, json.JSONDecodeError) else "INVALID_CONFIG_JSON"
        print(json.dumps({"status": "BLOCKED", "code": code}))
        raise SystemExit(1)
    except (KeyError, TypeError, OSError):
        print(json.dumps({"status": "BLOCKED", "code": "CONFIG_UNAVAILABLE_OR_INCOMPLETE"}))
        raise SystemExit(1)
