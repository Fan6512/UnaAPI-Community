"""RC1-only D5 Compose bridge; never a persistent-site migration entry."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
SOURCE = "49909f9e32afd617213a05abb5dd4b834859dcc9"
APP = "764736372a0311b2a7fe1fcd35d3e76dfdffc006"
SQL35 = "0035_channel_mirror_operations.sql"
IMAGE = "mysql:8.4.10@sha256:870634c634aae968ea1a93e5c094a14e00c692da2ee9bed956b3dfcc7bd08cb0"
LOG_LIMIT = 16 * 1024


def command(args, *, data=None):
    result = subprocess.run(list(map(str, args)), input=data, capture_output=True, timeout=600)
    if result.returncode:
        # Child output may contain DSNs; only protocol-safe failure is public.
        raise RuntimeError("v5_child_command_failed")
    return result.stdout


def docker(*args, data=None):
    return command(["docker", "--context", "default", *args], data=data)


def save(state, name, value):
    path = state / "evidence" / name
    temporary = path.with_suffix(".tmp")
    temporary.write_text(json.dumps(value, indent=2) + "\n")
    temporary.replace(path)


def observe(query):
    queries = {
        "registrations": "SELECT version FROM schema_migrations ORDER BY version",
        "attempts": "SELECT version,checksum,phase FROM schema_migration_attempts ORDER BY version",
        "columns": "SELECT TABLE_NAME,COLUMN_NAME,COLUMN_TYPE,IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() ORDER BY TABLE_NAME,ORDINAL_POSITION",
        "constraints": "SELECT TABLE_NAME,CONSTRAINT_NAME,CONSTRAINT_TYPE FROM information_schema.TABLE_CONSTRAINTS WHERE TABLE_SCHEMA=DATABASE() ORDER BY TABLE_NAME,CONSTRAINT_NAME",
    }
    result = {"status": "NOT_COMPLETED", "observations": {}}
    for name, sql in queries.items():
        try:
            result[name] = query(sql)
            result["observations"][name] = {"status": "COMPLETE"}
        except Exception as error:
            result[name] = None
            result["observations"][name] = {"status": "FAILED", "error_type": type(error).__name__}
    result["status"] = "COMPLETE" if all(v["status"] == "COMPLETE" for v in result["observations"].values()) else "PARTIAL"
    return result


def execute_observed(state, invoke, query, diagnose=None):
    """Persist child failure before secondary checks; never print child output."""
    outcome = {"status": "STARTING", "exit_code": None, "evidence_errors": []}
    errors = outcome["evidence_errors"]
    def persist(name, value):
        try:
            save(state, name, value)
        except OSError as error:
            errors.append({"file": name, "error_type": type(error).__name__})
    persist("v5-after.json", {"status": "NOT_COMPLETED", "observations": {}})
    persist("v5-outcome.json", outcome)
    try:
        child = invoke()
        outcome.update(status="RETURNED", exit_code=child.returncode)
        stdout, stderr = child.stdout, child.stderr
    except subprocess.TimeoutExpired as error:
        outcome["status"] = "UNKNOWN_TIMEOUT"
        stdout, stderr = error.stdout or b"", error.stderr or b""
    except OSError as error:
        outcome.update(status="SPAWN_FAILED", error_type=type(error).__name__)
        stdout, stderr = b"", b""
    for name, data in (("stdout", stdout), ("stderr", stderr)):
        outcome[name + "_sha256"] = hashlib.sha256(data).hexdigest()
        outcome[name + "_bytes"] = len(data)
        outcome[name + "_truncated"] = len(data) > LOG_LIMIT
    outcome.update(output_complete=outcome["status"] == "RETURNED", stdout_capture="HASH_ONLY", stderr_capture_limit=LOG_LIMIT)
    persist("v5-outcome.json", outcome)
    try:
        path = state / "private/v5-migrator-stderr.log"
        with path.open("wb") as stream:
            path.chmod(0o600)
            stream.write(stderr[:LOG_LIMIT])
    except OSError as error:
        errors.append({"file": "v5-migrator-stderr.log", "error_type": type(error).__name__})
    after = observe(query)
    persist("v5-after.json", after)
    if diagnose is not None:
        try:
            diagnostic = diagnose()
            persist("v5-runtime-after.json", diagnostic)
            if diagnostic.get("status") != "COMPLETE":
                errors.append({"file": "v5-runtime-after.json", "status": "INCOMPLETE"})
        except Exception as error:
            errors.append({"file": "v5-runtime-after.json", "error_type": type(error).__name__})
    outcome["evidence_status"] = "PARTIAL" if errors else "COMPLETE"
    persist("v5-outcome.json", outcome)
    if outcome["exit_code"] != 0 or outcome["status"] != "RETURNED":
        raise RuntimeError("v5_migrator_failed_exit_" + str(outcome["exit_code"]) + "_" + outcome["status"]) from None
    if errors or after["status"] != "COMPLETE":
        raise RuntimeError("v5_evidence_incomplete") from None
    return after


def package_member(member, destination):
    import tarfile
    if not (member.isdir() or member.isfile()):
        raise tarfile.FilterError("v5_package_nonregular_member")
    filtered = tarfile.data_filter(member, destination)
    if member.isdir():
        if member.mode != 0o755:
            raise tarfile.FilterError("v5_package_directory_not_traversable")
        # data_filter discards directory modes; retain the fixed public package contract.
        return filtered.replace(mode=member.mode)
    if member.name.removeprefix("./") == "migrator" and member.mode != 0o555:
        raise tarfile.FilterError("v5_package_binary_mode_mismatch")
    return filtered


def runtime_snapshot(package, image, name=None):
    result = {"status": "COMPLETE", "image": {k: image.get(k) for k in ("Id", "Os", "Architecture", "RepoDigests")},
              "image_user": image.get("Config", {}).get("User"), "paths": {},
              "container": {"status": "NOT_CREATED" if name is None else "UNKNOWN"},
              "process_identity": {"status": "NOT_RUN", "reason": "no_exec_probe"},
              "host_identity": {"uid": os.geteuid() if hasattr(os, "geteuid") else None,
                                "gid": os.getegid() if hasattr(os, "getegid") else None}}
    if result["image_user"] is None or any(result["image"][k] is None for k in result["image"]):
        result["status"] = "PARTIAL"
    paths = {"package": package, "binary": package / "migrator", "only35": package / "only35", "migrations": package / "migrations"}
    paths.update({"host_parent_" + str(i): path for i, path in enumerate(package.parents)})
    for label, path in paths.items():
        try:
            info = path.lstat()
            result["paths"][label] = {"status": "OBSERVED", "mode": oct(stat.S_IMODE(info.st_mode)), "uid": info.st_uid, "gid": info.st_gid,
                                      "symlink": stat.S_ISLNK(info.st_mode), "size": info.st_size}
            if path.is_symlink():
                result["status"] = "PARTIAL"
        except OSError as error:
            result["paths"][label] = {"status": "UNKNOWN", "error_type": type(error).__name__}
            result["status"] = "PARTIAL"
    try:
        mounts = []
        for line in Path("/proc/self/mountinfo").read_text().splitlines():
            fields = line.split()
            mountpoint = Path(fields[4].replace("\\040", " ").replace("\\134", "\\"))
            if mountpoint == package or mountpoint in package.parents:
                separator = fields.index("-")
                flags = set(fields[5].split(",")) | set(fields[separator + 3].split(","))
                mounts.append((len(str(mountpoint)), {"status": "OBSERVED", "filesystem": fields[separator + 1],
                    "flags": sorted(flags & {"ro", "rw", "noexec", "exec", "nosuid", "nodev", "relatime", "noatime"})}))
        if not mounts:
            raise ValueError("mount_not_found")
        result["host_mount"] = max(mounts, key=lambda entry: entry[0])[1]
    except (OSError, ValueError, IndexError) as error:
        result["host_mount"] = {"status": "UNKNOWN", "error_type": type(error).__name__}
        result["status"] = "PARTIAL"
    if name is not None:
        try:
            actual, = json.loads(docker("inspect", name))
            config, host = actual["Config"], actual["HostConfig"]
            result["container"] = {"status": "OBSERVED", "user": config.get("User"), "image_matches": actual["Image"] == image["Id"],
                "entrypoint_matches": actual.get("Path") == "/release/migrator", "working_directory": config.get("WorkingDir"),
                "arguments_match": actual.get("Args") == ["-dir", "/release/only35"], "readonly_rootfs": host.get("ReadonlyRootfs"),
                "cap_drop": host.get("CapDrop"), "security_options": host.get("SecurityOpt"),
                "mounts": [{"type": m.get("Type"), "destination": m.get("Destination"), "rw": m.get("RW"),
                            "source_matches_package": m.get("Source") == str(package)} for m in actual.get("Mounts", [])]}
            release_mounts = [m for m in actual.get("Mounts", []) if m.get("Destination") == "/release"]
            if (config.get("User") is None or len(release_mounts) != 1
                    or any(m.get("Type") != "bind" or m.get("Source") != str(package) or m.get("RW") is not False for m in release_mounts)):
                result["status"] = "PARTIAL"
        except Exception as error:
            result["container"] = {"status": "UNKNOWN", "error_type": type(error).__name__}
            result["status"] = "PARTIAL"
    return result


def sanitize(state):
    values = []
    password = state / "private/v5-migrator-password"
    if password.exists():
        values.append(password.read_text(encoding="utf-8"))
    env = state / "private/compose.env"
    if env.exists():
        for line in env.read_text(encoding="utf-8").splitlines():
            key, _, value = line.partition("=")
            if any(k in key for k in ("PASSWORD", "SECRET", "CREDENTIAL", "KEK", "DSN", "REDIS_URL", "TOKEN")):
                values.append(value)
    values += [v for k, v in os.environ.items() if any(n in k for n in ("PASSWORD", "SECRET", "TOKEN", "DSN", "CREDENTIAL"))]
    for keyring in (state / "private").glob("*keyring.json"):
        values += list(json.loads(keyring.read_text(encoding="utf-8"))["keys"].values())
    canary = state / "runtime/raw-canaries"
    if canary.exists():
        values += [v for raw in canary.read_text(encoding="utf-8").splitlines() for v in (raw, raw.removeprefix("sk-"))]
    sources = list((state / "private").glob("*.log"))
    for name in ("core-evidence.json", "fork-results.json", "fork-diagnostic.json", "channel-outbox.json", "billing-results.json", "rc1-channel-outbox.json"):
        src = state / "runtime" / name
        if src.exists():
            sources.append(src)
    for src in sources:
        data = src.read_bytes()
        for value in sorted(set(values), key=len, reverse=True):
            if value:
                value = value.encode("utf-8")
                data = data.replace(value, b"[REDACTED]")
                # A bounded raw fragment may end in the middle of a known credential.
                if src.name == "v5-migrator-stderr.log":
                    for size in range(min(len(value) - 1, len(data)), 0, -1):
                        if data.endswith(value[:size]):
                            data = data[:-size] + b"[REDACTED_TRUNCATED]"
                            break
        data = data.decode("utf-8", errors="replace")
        data = re.sub(r"\S*@(?:tcp|unix)\([^\r\n]*", "[REDACTED_DSN]", data)
        data = re.sub(r"(?i)(?:mysql|redis|rediss|https?)://[^\s\"']+", "[REDACTED_URL]", data)
        data = re.sub(r"(?i)\b(Basic|Bearer)\s+[^\s\"']+", r"\1 [REDACTED]", data)
        data = re.sub(r'(?i)(\b(?:authorization|proxy-authorization|x-api-key)[ \t]*:[ \t]*)[^\r\n]*', r'\1[REDACTED]', data)
        data = re.sub(r'(?i)("(?:authorization|proxy-authorization|x-api-key)"\s*:\s*)"[^"\r\n]*"', r'\1"[REDACTED]"', data)
        data = re.sub(r'(?i)(\b(?:password|passwd|pwd|token|access[_-]?token|api[_-]?key|x-api-key|secret|authorization|MIGRATOR_MYSQL_DSN)\b[\"\s:=]+)[^\s,;\"\']+', r'\1[REDACTED]', data)
        data = re.sub(r"sk-una-[A-Za-z0-9]+|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+", "[REDACTED]", data)
        if src.name == "v5-migrator-stderr.log":
            encoded = data.encode("utf-8")
            data = encoded[:LOG_LIMIT].decode("utf-8", errors="ignore")
            save(state, "v5-stderr-redaction.json", {"status": "COMPLETE", "sanitized_bytes": len(data.encode("utf-8")), "sanitized_truncated": len(encoded) > LOG_LIMIT})
        target = state / "evidence" / src.name
        temporary = target.with_suffix(".tmp")
        temporary.write_text(data, encoding="utf-8")
        temporary.replace(target)


def remember_volumes(state, actual, project):
    path = state / "evidence/v5-resource-inventory.json"
    inventory = {"project": project, "status": "COMPLETE", "volumes": {}}
    diagnostic = {"schema_version": 1, "stage": "container_identity", "project": project,
                  "container_id": None, "classification": "UNKNOWN", "missing_fields": []}

    def reject(code, classification="UNKNOWN", error=None):
        diagnostic.update(reason=code, classification=classification)
        if error is not None:
            diagnostic["error_type"] = type(error).__name__
        try:
            rejection_path = state / "evidence/v5-volume-rejections.json"
            rejections = json.loads(rejection_path.read_text()) if rejection_path.exists() else []
            rejections.append(diagnostic)
            save(state, "v5-volume-rejections.json", rejections)
            if inventory.get("project") == project:
                inventory["status"] = "PARTIAL"
                save(state, "v5-resource-inventory.json", inventory)
        except (OSError, ValueError, AttributeError, TypeError) as failure:
            raise RuntimeError(code + ":EVIDENCE_WRITE_FAILED:" + type(failure).__name__) from None
        raise RuntimeError(code) from None

    try:
        if path.exists():
            inventory = json.loads(path.read_text())
        if inventory["project"] != project or not isinstance(inventory["volumes"], dict):
            reject("VOLUME_INVENTORY_INVALID")
    except (OSError, ValueError, KeyError, TypeError) as error:
        inventory = {"project": project, "status": "PARTIAL", "volumes": {}}
        reject("VOLUME_INVENTORY_UNREADABLE", error=error)
    if not isinstance(actual, dict) or not re.fullmatch(r"[a-f0-9]{64}", str(actual.get("Id", ""))):
        reject("CONTAINER_ID_UNVERIFIED")
    diagnostic["container_id"] = actual["Id"]
    config, host = actual.get("Config"), actual.get("HostConfig")
    if not isinstance(config, dict) or not isinstance(config.get("Labels"), dict):
        diagnostic["missing_fields"] = ["Config.Labels"]
        reject("CONTAINER_PROJECT_UNVERIFIED")
    owner = config["Labels"].get("com.docker.compose.project")
    diagnostic["container_project_matches"] = owner in (project, project + "-d6")
    if not diagnostic["container_project_matches"]:
        reject("CONTAINER_FOREIGN_PROJECT", "FOREIGN_OR_EXTERNAL")
    if not isinstance(actual.get("Mounts"), list) or not isinstance(host, dict):
        diagnostic["missing_fields"] = [key for key in ("Mounts", "HostConfig") if key not in actual]
        reject("CONTAINER_MOUNTS_UNVERIFIED")
    if not all(isinstance(m, dict) and m.get("Type") in ("volume", "bind", "tmpfs", "image") for m in actual["Mounts"]):
        reject("MOUNT_TYPE_UNVERIFIED")
    for mount in actual["Mounts"]:
        if mount.get("Type") != "volume":
            continue
        name = mount.get("Name")
        destination = mount.get("Destination")
        diagnostic = {"schema_version": 1, "stage": "volume_identity", "project": project,
                      "container_id": actual["Id"], "classification": "UNKNOWN", "mount_type": "volume",
                      "volume_fingerprint": hashlib.sha256(str(name).encode()).hexdigest(),
                      "destination": destination if destination == "/var/lib/mysql" else None,
                      "destination_fingerprint": hashlib.sha256(str(destination).encode()).hexdigest(), "missing_fields": [],
                      "labels": None, "options_empty": None, "config_declares_destination": None,
                      "host_mount_target_count": None, "host_mount_sources_empty": None,
                      "bind_target_match": None, "volumes_from_empty": None, "references_verified": False}
        if not isinstance(name, str) or len(name) > 255 or not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", name):
            reject("VOLUME_NAME_UNVERIFIED")
        if re.fullmatch(r"[a-f0-9]{64}", name):
            diagnostic["volume_name"] = name
        try:
            volume, = json.loads(docker("volume", "inspect", name))
            if not isinstance(volume, dict):
                raise ValueError("volume_inspect_not_object")
        except Exception as error:
            reject("VOLUME_INSPECT_FAILED", error=error)
        required = ("Name", "Driver", "Scope", "Labels", "Options")
        diagnostic["missing_fields"] = [key for key in required if key not in volume]
        diagnostic.update(driver="local" if volume.get("Driver") == "local" else "UNVERIFIED",
                          scope="local" if volume.get("Scope") == "local" else "UNVERIFIED")
        if diagnostic["missing_fields"]:
            reject("VOLUME_INSPECT_INCOMPLETE")
        if volume["Name"] != name:
            reject("VOLUME_NAME_MISMATCH")
        labels = {} if volume["Labels"] is None else volume["Labels"]
        if not isinstance(labels, dict):
            reject("VOLUME_LABELS_UNVERIFIED")
        volume_owner = labels.get("com.docker.compose.project")
        logical = labels.get("com.docker.compose.volume")
        marker = "com.docker.volume.anonymous"
        diagnostic["labels"] = {"compose_project": "ABSENT" if volume_owner is None else "MATCH" if volume_owner == owner else "FOREIGN",
                                "compose_volume_matches_name": isinstance(logical, str) and name == owner + "_" + logical,
                                "anonymous_marker": "ABSENT" if marker not in labels else "EMPTY" if labels[marker] == "" else "INVALID",
                                "other_key_count": len(set(labels) - {marker, "com.docker.compose.project", "com.docker.compose.volume"})}
        if volume_owner is not None and volume_owner != owner:
            reject("VOLUME_FOREIGN_LABEL", "FOREIGN_OR_EXTERNAL")
        if volume["Driver"] != "local" or volume["Scope"] != "local":
            reject("VOLUME_DRIVER_UNSUPPORTED")
        diagnostic["options_empty"] = volume["Options"] in (None, {})
        if not diagnostic["options_empty"]:
            reject("VOLUME_OPTIONS_UNVERIFIED")
        if not isinstance(destination, str) or not destination.startswith("/"):
            reject("VOLUME_DESTINATION_UNVERIFIED")
        if len([m for m in actual["Mounts"] if m.get("Destination") == destination]) != 1:
            reject("VOLUME_DESTINATION_CONFLICT")
        host_mounts = [] if host.get("Mounts") is None else host["Mounts"]
        binds = [] if host.get("Binds") is None else host["Binds"]
        diagnostic["missing_fields"].extend("HostConfig." + key for key in ("Binds", "VolumesFrom") if key not in host)
        if (not isinstance(host_mounts, list) or not all(isinstance(m, dict) and m.get("Type") in ("volume", "bind", "tmpfs", "image")
                and isinstance(m.get("Target"), str) and ("Source" not in m or isinstance(m["Source"], str)) for m in host_mounts)
                or not isinstance(binds, list) or not all(isinstance(b, str) and len(b.split(":")) in (2, 3) for b in binds)
                or "VolumesFrom" not in host or "Binds" not in host
                or (host["VolumesFrom"] is not None and not isinstance(host["VolumesFrom"], list))):
            reject("VOLUME_HOST_CONFIG_INCOMPLETE")
        targets = [m for m in host_mounts if m.get("Target") == destination]
        bind_targets = [b for b in binds if len(b.split(":")) >= 2 and b.split(":")[1] == destination]
        diagnostic.update(config_declares_destination=isinstance(config.get("Volumes"), dict) and destination in config["Volumes"],
                          host_mount_target_count=len(targets), host_mount_sources_empty=all(not m.get("Source") for m in targets),
                          bind_target_match=bool(bind_targets), volumes_from_empty=not bool(host["VolumesFrom"]))
        if host["VolumesFrom"]:
            reject("VOLUME_INHERITED_REFERENCE", "FOREIGN_OR_EXTERNAL")
        if volume_owner == owner:
            if not diagnostic["labels"]["compose_volume_matches_name"] or marker in labels:
                reject("VOLUME_PROJECT_IDENTITY_CONFLICT")
            if not ((len(targets) == 1 and targets[0].get("Type") == "volume" and targets[0].get("Source") == name and not bind_targets)
                    or (not targets and len(bind_targets) == 1 and bind_targets[0].split(":")[0] == name)):
                reject("VOLUME_PROJECT_SOURCE_UNVERIFIED")
            kind = "PROJECT_OWNED"
        else:
            if bind_targets or any(m.get("Source") for m in targets):
                reject("VOLUME_EXPLICIT_MOUNT", "FOREIGN_OR_EXTERNAL")
            if logical is not None or set(labels) - {marker} or (marker in labels and labels[marker] != ""):
                reject("VOLUME_LABELS_UNVERIFIED")
            if not re.fullmatch(r"[a-f0-9]{64}", name):
                reject("VOLUME_ANONYMOUS_NAME_UNVERIFIED")
            if (len(targets) > 1 or any(m.get("Type") != "volume" or m.get("VolumeOptions") not in (None, {}, {"NoCopy": False}) for m in targets)):
                reject("VOLUME_MOUNT_OPTIONS_UNVERIFIED")
            # Empty sources create new volumes; a named/inherited source is never accepted here.
            if not targets:
                if not diagnostic["config_declares_destination"]:
                    reject("VOLUME_DESTINATION_UNVERIFIED")
                if not re.fullmatch(r"sha256:[a-f0-9]{64}", str(actual.get("Image", ""))):
                    reject("VOLUME_IMAGE_DECLARATION_UNVERIFIED")
                try:
                    image, = json.loads(docker("image", "inspect", actual["Image"]))
                    diagnostic["image_declares_destination"] = image["Id"] == actual["Image"] and destination in image["Config"]["Volumes"]
                except Exception as error:
                    reject("VOLUME_IMAGE_DECLARATION_UNVERIFIED", error=error)
                if not diagnostic["image_declares_destination"]:
                    reject("VOLUME_IMAGE_DECLARATION_UNVERIFIED")
            diagnostic["creation_source"] = "ENGINE_EMPTY_SOURCE" if targets else "IMAGE_IMPLICIT_VOLUME"
            kind = "VERIFIED_ANONYMOUS"
        try:
            references = docker("ps", "-aq", "--no-trunc", "--filter", "volume=" + name).decode().splitlines()
            if actual["Id"] not in references or not all(re.fullmatch(r"[a-f0-9]{64}", cid) for cid in references):
                reject("VOLUME_REFERENCES_UNVERIFIED")
            # This fixed Compose uses no shared volumes; labels cannot prove a second holder is ours.
            if any(cid != actual["Id"] for cid in references):
                reject("VOLUME_EXTERNAL_REFERENCE", "FOREIGN_OR_EXTERNAL")
        except RuntimeError as error:
            if str(error).startswith("VOLUME_"):
                raise
            reject("VOLUME_REFERENCES_UNVERIFIED", error=error)
        except Exception as error:
            reject("VOLUME_REFERENCES_UNVERIFIED", error=error)
        diagnostic.update(classification=kind, references_verified=True)
        inventory["volumes"][name] = {"container_id": actual["Id"], "project": owner, "kind": kind,
                                      "identity_verified": True, "checks": diagnostic}
        save(state, "v5-resource-inventory.json", inventory)
    save(state, "v5-resource-inventory.json", inventory)


def remove_owned_container(state, actual, project, force=False):
    remember_volumes(state, actual, project)
    docker("rm", "-v", *(("-f",) if force else ()), actual["Id"])


def capture_resources(state, project):
    try:
        for owner in (project, project + "-d6"):
            for cid in docker("ps", "-aq", "--filter", "label=com.docker.compose.project=" + owner).decode().splitlines():
                actual, = json.loads(docker("inspect", cid))
                remember_volumes(state, actual, project)
        path = state / "evidence/v5-resource-inventory.json"
        if not path.exists():
            save(state, "v5-resource-inventory.json", {"project": project, "status": "COMPLETE", "volumes": {}})
    except Exception as error:
        path = state / "evidence/v5-resource-inventory.json"
        try:
            inventory = json.loads(path.read_text()) if path.exists() else {"project": project, "volumes": {}}
        except (OSError, ValueError):
            inventory = {"project": project, "volumes": {}}
        if not isinstance(inventory, dict):
            inventory = {"project": project, "volumes": {}}
        inventory.update(status="PARTIAL", error_type=type(error).__name__)
        save(state, "v5-resource-inventory.json", inventory)
        raise RuntimeError("v5_resource_inventory_incomplete") from None


def recorded_volumes_absent(state, project):
    path = state / "evidence/v5-resource-inventory.json"
    if not path.exists():
        return {"status": "UNKNOWN", "volumes": {}}
    try:
        inventory = json.loads(path.read_text())
        if (inventory.get("project") != project or inventory.get("status") not in ("COMPLETE", "PARTIAL")
                or not isinstance(inventory.get("volumes"), dict)):
            return {"status": "UNKNOWN", "volumes": {}}
    except (OSError, ValueError, AttributeError) as error:
        return {"status": "UNKNOWN", "volumes": {}, "error_type": type(error).__name__}
    result = {"status": "PASS" if inventory["status"] == "COMPLETE" else "UNKNOWN", "volumes": {}}
    for name, identity in inventory["volumes"].items():
        try:
            if not identity["identity_verified"] or not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", name):
                raise ValueError("invalid_volume_identity")
            # Compare full IDs locally; Docker name-filter semantics are not an absence proof.
            remaining = docker("volume", "ls", "-q").decode().splitlines()
            status = "REMAINING" if name in remaining else "ABSENT"
            result["volumes"][name] = {**identity, "status": status}
        except Exception as error:
            result["volumes"][name] = {"status": "UNKNOWN", "error_type": type(error).__name__}
            status = "UNKNOWN"
        if status != "ABSENT":
            result["status"] = "BLOCKED"
    return result


def delete_sensitive_directory(state, name):
    path = state / name
    entry = {"deletion_executed": False}
    failed_path = None
    def deletion_error(function, target, error):
        nonlocal failed_path
        failed_path = Path(target)
        raise error
    try:
        if path.is_symlink():
            raise ValueError("unsafe_sensitive_directory")
        if path.exists():
            entry["deletion_executed"] = True
            shutil.rmtree(path, onexc=deletion_error)
        entry["absent"] = not os.path.lexists(path)
    except Exception as error:
        entry.update(absent=False, error_type=type(error).__name__)
        failure = failed_path or getattr(error, "filename", None)
        if failure:
            failing = Path(failure)
            try:
                entry["failed_relative_path"] = str(failing.relative_to(state))
                for label, target in (("target", failing), ("parent", failing.parent)):
                    info = target.lstat()
                    entry[label] = {"uid": info.st_uid, "gid": info.st_gid, "mode": oct(stat.S_IMODE(info.st_mode))}
            except (OSError, ValueError):
                entry["path_metadata"] = "UNKNOWN"
    return entry


def finalize(state, project, down_status, d6_status):
    assert state.name == "test-rc0" and state.parent == Path(os.environ["RUNNER_TEMP"])
    assert not state.is_symlink()
    receipt = {"status": "BLOCKED", "compose_down_executed": down_status != -1,
               "compose_down_exit_code": None if down_status == -1 else down_status,
               "d6_cleanup_executed": d6_status != -1,
               "d6_cleanup_exit_code": None if d6_status == -1 else d6_status,
               "resources": {}, "directories": {}}
    try:
        sanitize(state)
        receipt["sanitization"] = "PASS"
    except Exception as error:
        receipt["sanitization"] = "FAILED"
        receipt["sanitization_error_type"] = type(error).__name__
    for kind, args in (("containers", ("ps", "-aq")), ("volumes", ("volume", "ls", "-q")), ("networks", ("network", "ls", "-q"))):
        checks = []
        for owner in (project, project + "-d6"):
            try:
                remaining = docker(*args, "--filter", "label=com.docker.compose.project=" + owner).decode().splitlines()
                checks.append({"project": owner, "status": "ABSENT" if not remaining else "REMAINING", "remaining_count": len(remaining)})
            except Exception as error:
                checks.append({"project": owner, "status": "UNKNOWN", "error_type": type(error).__name__})
        receipt["resources"][kind] = checks
    receipt["recorded_volumes"] = recorded_volumes_absent(state, project)
    if down_status == -1 and d6_status == -1 and not (state / "evidence/v5-resource-inventory.json").exists():
        receipt["recorded_volumes"] = {"status": "NOT_CREATED", "volumes": {}}
    for name in ("private", "runtime"):
        receipt["directories"][name] = delete_sensitive_directory(state, name)
    complete = (down_status in (0, -1) and d6_status in (0, -1) and receipt["sanitization"] == "PASS"
                and all(c["status"] == "ABSENT" for checks in receipt["resources"].values() for c in checks)
                and receipt["recorded_volumes"]["status"] in ("PASS", "NOT_CREATED")
                and all(c["absent"] for c in receipt["directories"].values()))
    receipt["status"] = "PASS" if complete else "BLOCKED"
    save(state, "v5-cleanup.json", receipt)
    if not complete:
        raise RuntimeError("v5_cleanup_or_sanitization_incomplete")


def verify_package(package):
    receipt = json.loads((package / "package.json").read_text())
    assert receipt["migrator_source_sha"] == SOURCE
    assert receipt["runtime_image"] == IMAGE
    assert receipt["migrator_binary_sha256"] == "ff922c09b9099c5b09bc8eb4a99a6efa82ff86b610aaa4b80b5dbc8f65d340ab"
    assert hashlib.sha256((package / "migrator").read_bytes()).hexdigest() == receipt["migrator_binary_sha256"]
    manifest = receipt["migration_manifest"]
    assert len(manifest) == 37
    paths = command(["git", "ls-tree", "--name-only", SOURCE + ":services/business-api/migrations"]).decode().splitlines()
    names = sorted(n for n in paths if n.endswith(".sql"))
    assert sorted(manifest) == names == sorted(p.name for p in (package / "migrations").iterdir())
    for name, digest in manifest.items():
        assert Path(name).name == name and name.endswith(".sql")
        assert hashlib.sha256(command(["git", "show", SOURCE + ":services/business-api/migrations/" + name])).hexdigest() == digest
        assert hashlib.sha256((package / "migrations" / name).read_bytes()).hexdigest() == digest
    assert sorted(p.name for p in (package / "only35").iterdir()) == [SQL35]
    assert hashlib.sha256((package / "only35" / SQL35).read_bytes()).hexdigest() == manifest[SQL35]
    if os.name == "posix":
        for path in (package, package / "migrations", package / "only35"):
            if path.is_symlink() or stat.S_IMODE(path.stat().st_mode) != 0o755:
                raise RuntimeError("v5_package_directory_mode_mismatch")
        if stat.S_IMODE((package / "migrator").stat().st_mode) & 0o111 != 0o111:
            raise RuntimeError("v5_package_binary_not_executable")
    return receipt


def run(mode):
    assert sys.platform == "linux" and os.uname().machine == "x86_64"
    assert os.environ.get("GITHUB_ACTIONS") == "true" and os.environ.get("RUNNER_ENVIRONMENT") == "github-hosted"
    assert os.environ.get("TEST_V5") == "true" and os.environ.get("TEST_RC1") == "true"
    assert not any(os.environ.get(k) for k in ("DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"))
    context, = json.loads(docker("context", "inspect", "default"))
    assert context["Endpoints"]["docker"]["Host"] == "unix:///var/run/docker.sock"
    assert not command(["git", "diff", APP, "--", "services", "apps", "integrations", "deploy/api-key-poc"])
    state = Path(os.environ["RUNNER_TEMP"]) / "test-rc0"
    project = "una-rc0-" + os.environ["GITHUB_RUN_ID"] + "-" + os.environ["GITHUB_RUN_ATTEMPT"]
    package = state / "v5-package"
    if mode == "finalize":
        finalize(state, project, int(sys.argv[2]), int(sys.argv[3]))
        return
    if mode == "cleanup":
        capture_resources(state, project)
        name = project + "-d6"
        found = docker("ps", "-aq", "--filter", "label=com.docker.compose.project=" + name).decode().splitlines()
        for cid in found:
            actual, = json.loads(docker("inspect", cid))
            assert actual["Name"] in ("/" + name, "/" + name + "-build")
            assert actual["Config"]["Labels"]["com.docker.compose.project"] == project + "-d6"
            remove_owned_container(state, actual, project, force=True)
        assert not docker("ps", "-aq", "--filter", "label=com.docker.compose.project=" + project + "-d6").strip()
        save(state, "v5-compose-cleanup.json", {"status": "PASS", "container": name, "removed": found, "absent": True})
        return
    if mode == "prepare":
        import io
        import tarfile
        import zipfile
        archive = (state.parent / "v5-d5.zip").read_bytes()
        assert hashlib.sha256(archive).hexdigest() == "fcf911c96d9943fae0c669e9ef39e5bfb86a257a595daa1ff69a84d570f3e9c2"
        with zipfile.ZipFile(io.BytesIO(archive)) as zipped:
            assert zipped.namelist() == ["s4-d5-migrator.tar.gz"]
            data = zipped.read("s4-d5-migrator.tar.gz")
        assert hashlib.sha256(data).hexdigest() == "4fbb01a7bc9e5861b934612a2d4ba7e9499954b231c11286d7fe0d4484ed5913"
        package.mkdir()
        with tarfile.open(fileobj=io.BytesIO(data)) as tar:
            assert all(m.isfile() or m.isdir() for m in tar.getmembers())
            tar.extractall(package, filter=package_member)
        receipt = verify_package(package)
        pre = state / "v5-pre"
        pre.mkdir()
        for name in receipt["migration_manifest"]:
            if name != SQL35:
                (pre / name).write_bytes((package / "migrations" / name).read_bytes())
        overlay_path = state / "override.json"
        overlay = json.loads(overlay_path.read_text())
        import secrets
        secret = secrets.token_hex(32)
        (state / "private/v5-migrator-password").write_text(secret)
        (state / "private/v5-migrator-password").chmod(0o600)
        overlay["services"]["migrate"] = {"image": IMAGE, "entrypoint": ["/release/migrator"], "command": ["-dir", "/pre"],
            "environment": {"MYSQL_DSN": f"s4v5:{secret}@tcp(mysql:3306)/unaapi?parseTime=true&multiStatements=true&charset=utf8mb4"},
            "volumes": [str(package) + ":/release:ro", str(pre) + ":/pre:ro"]}
        overlay_path.write_text(json.dumps(overlay))
        save(state, "v5-package.json", receipt)
        return
    assert mode in ("bootstrap", "execute")
    receipt = verify_package(package)
    network = project + "_poc"
    info, = json.loads(docker("network", "inspect", network))
    assert info["Internal"] is True and info["Labels"]["com.docker.compose.project"] == project
    mysql = docker("ps", "-aq", "--filter", "label=com.docker.compose.project=" + project,
                   "--filter", "label=com.docker.compose.service=mysql").decode().splitlines()
    assert len(mysql) == 1 and len(info["Containers"]) == 1
    container, = json.loads(docker("inspect", mysql[0]))
    image, = json.loads(docker("image", "inspect", IMAGE))
    assert image["Os"] == "linux" and image["Architecture"] == "amd64"
    assert any(d.endswith("@" + IMAGE.split("@")[1]) for d in image["RepoDigests"])
    assert container["Image"] == image["Id"] and not container["HostConfig"]["PortBindings"]
    secret = (state / "private/v5-migrator-password").read_text()
    import re
    assert re.fullmatch("[a-f0-9]{64}", secret)
    if mode == "bootstrap":
        pre = state / "v5-pre"
        assert sorted(p.name for p in pre.iterdir()) == sorted(set(receipt["migration_manifest"]) - {SQL35})
        assert all(hashlib.sha256(p.read_bytes()).hexdigest() == receipt["migration_manifest"][p.name] for p in pre.iterdir())
        sql = (f"CREATE USER 's4v5'@'%' IDENTIFIED BY '{secret}';"
               "GRANT ALL ON unaapi.* TO 's4v5'@'%';"
               "GRANT SELECT ON performance_schema.threads TO 's4v5'@'%';"
               "GRANT SELECT ON performance_schema.metadata_locks TO 's4v5'@'%';")
        docker("exec", "-i", mysql[0], "sh", "-ec", 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot', data=sql.encode())
        return
    env = dict(line.split("=", 1) for line in (state / "private/compose.env").read_text().splitlines())
    expected_host = container["Config"]["Hostname"]
    def query(sql):
        raw = docker("exec", "-i", mysql[0], "sh", "-ec",
                     'IFS= read -r MYSQL_PWD; export MYSQL_PWD; exec mysql --batch --skip-column-names -us4v5 unaapi', data=(secret + "\n" + sql).encode())
        return [row.split("\t") for row in raw.decode().splitlines()]
    identity = query("SELECT VERSION(),DATABASE(),CURRENT_USER(),@@hostname")
    assert identity == [["8.4.10", "unaapi", "s4v5@%", expected_host]]
    def metadata(observation, names):
        assert observation["registrations"] == [[n] for n in sorted(names)]
        assert observation["attempts"] == [[n, receipt["migration_manifest"][n], "recorded"] for n in sorted(names)]
    before = observe(query)
    save(state, "v5-before.json", {"identity": identity, "image": {k:image[k] for k in ("Id", "Os", "Architecture", "RepoDigests")}, **before})
    assert before["status"] == "COMPLETE"
    metadata(before, set(receipt["migration_manifest"]) - {SQL35})
    assert not any(r[0] in ("channel_mirror_state", "channel_mirror_operations") or r[1] == "confirmed_mirror_operation_id" for r in before["columns"])
    # The only network member is the just-created synthetic database; DSN never printed.
    run_env = dict(os.environ, MIGRATOR_PACKAGE_DIR=str(package), MIGRATOR_NETWORK=network,
                   MIGRATOR_MYSQL_DSN=f"s4v5:{secret}@tcp(mysql:3306)/unaapi?parseTime=true&multiStatements=true&charset=utf8mb4")
    args = ["docker", "--context", "default", "compose", "-p", project + "-d6", "-f", str(ROOT / "deploy/s4-release/compose.migrator.yml")]
    name = project + "-d6"
    runtime_before = runtime_snapshot(package, image)
    save(state, "v5-runtime-before.json", runtime_before)
    if runtime_before["status"] != "COMPLETE":
        raise RuntimeError("v5_runtime_before_incomplete")
    after = execute_observed(state, lambda: subprocess.run(
        args + ["run", "--no-deps", "--name", name, "s4-migrator"],
        env=run_env, capture_output=True, timeout=600), query,
        diagnose=lambda: runtime_snapshot(package, image, name))
    actual, = json.loads(docker("inspect", name))
    assert actual["Config"]["Labels"]["com.docker.compose.project"] == project + "-d6"
    assert actual["Image"] == image["Id"] and actual["Path"] == "/release/migrator" and actual["Args"] == ["-dir", "/release/only35"]
    assert actual["HostConfig"]["ReadonlyRootfs"] and not actual["HostConfig"]["PortBindings"]
    mount, = [m for m in actual["Mounts"] if m["Destination"] == "/release"]
    assert mount["Source"] == str(package) and mount["RW"] is False
    metadata(after, receipt["migration_manifest"])
    assert any(r[0] == "channel_mappings" and r[1] == "confirmed_mirror_operation_id" for r in after["columns"])
    assert {"channel_mirror_state", "channel_mirror_operations"} <= {r[0] for r in after["columns"]}
    # Fixed migrator performs its own complete 0035 structure validation before registering.
    remove_owned_container(state, actual, project)
    assert not docker("ps", "-aq", "--filter", "label=com.docker.compose.project=" + project + "-d6").strip()
    save(state, "v5-compose.json", {"status": "PASS", "source": SOURCE, "app_source": APP, "compose_sha256": hashlib.sha256((ROOT / "deploy/s4-release/compose.migrator.yml").read_bytes()).hexdigest(), "container_removed": True})


if __name__ == "__main__":
    if sys.argv[1] == "sanitize":
        sanitize(Path(os.environ["RUNNER_TEMP"]) / "test-rc0")
    else:
        run(sys.argv[1])
