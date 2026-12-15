import json
import os
import re

from common import AGENT_ENV_MARKERS, FRAMEWORK_ROOT_COMMANDS, run_cmd


def empty_probe_result():
    return {
        "attempted": False,
        "built": False,
        "build_error": "",
        "verify_ok": None,
        "verify_supported": False,
        "verify_schema_version": None,
        "verify_catalog_schema_version": None,
        "verify_sources_count": 0,
        "verify_failed_checks": [],
        "verify_error": "",
        "catalog_loaded": False,
        "catalog_schema_version": None,
        "catalog_command_count": 0,
        "catalog_commands": [],
        "catalog_capabilities": [],
        "help_root_commands": [],
        "uncataloged_root_commands": [],
    }


def parse_help_root_commands(help_text):
    commands = []
    section = ""
    skip_sections = {
        "usage",
        "aliases",
        "examples",
        "flags",
        "global flags",
        "additional help topics",
    }
    for line in help_text.splitlines():
        if re.match(r"^[A-Za-z][A-Za-z0-9 _-]+:$", line.strip()):
            section = line.strip()[:-1].lower()
            continue
        if not section or section in skip_sections:
            continue
        match = re.match(r"^  ([a-zA-Z0-9][a-zA-Z0-9._-]*)(?:\s+.*|$)", line)
        if match:
            token = match.group(1)
            if token not in commands:
                commands.append(token)
    return commands


def pick_cmd_dir(mod_dir, cli_name, cmd_dirs):
    if cli_name and cli_name in cmd_dirs:
        return cli_name
    for d in cmd_dirs:
        main_go = mod_dir / "cmd" / d / "main.go"
        if main_go.is_file():
            text = main_go.read_text(encoding="utf-8", errors="ignore")
            if "github.com/lathe-cli/lathe/pkg/lathe" in text or "internal/generated" in text:
                return d
    return cmd_dirs[0] if cmd_dirs else ""


def go_version_leq_126(go_ver):
    parts = go_ver.strip().split(".")
    if len(parts) < 2:
        return True
    try:
        major, minor = int(parts[0]), int(parts[1])
        return (major, minor) <= (1, 26)
    except ValueError:
        return True


def run_runtime_probes(mod_dir, gomod, manifest, repo_scan, scratch_dir, is_local):
    result = empty_probe_result()
    cmd_dir = pick_cmd_dir(mod_dir, manifest.get("cli_name", ""), repo_scan.get("cmd_dirs", []))
    if not cmd_dir:
        return result
    result["attempted"] = True
    bin_dir = scratch_dir / "bin"
    bin_dir.mkdir(parents=True, exist_ok=True)
    bin_path = bin_dir / f"{cmd_dir}-{abs(hash(str(mod_dir))) % 10000}"
    build_env = os.environ.copy()
    if go_version_leq_126(gomod.get("go_version", "")):
        build_env["GOTOOLCHAIN"] = "go1.26.0"
    else:
        build_env["GOTOOLCHAIN"] = "auto"
    build_cmd = [
        "go",
        "build",
        "-mod=readonly",
        "-trimpath",
        "-o",
        str(bin_path),
        f"./cmd/{cmd_dir}",
    ]
    code, _, err = run_cmd(build_cmd, cwd=str(mod_dir), env=build_env, timeout=120)
    if code != 0:
        build_env["GOTOOLCHAIN"] = "auto"
        retry_cmd = list(build_cmd)
        if not is_local:
            retry_cmd = ["go", "build", "-trimpath", "-o", str(bin_path), f"./cmd/{cmd_dir}"]
        code, _, err = run_cmd(retry_cmd, cwd=str(mod_dir), env=build_env, timeout=120)
    if code != 0:
        result["build_error"] = err.strip()[:500]
        return result
    result["built"] = True
    probe_home = scratch_dir / "probe-home"
    probe_xdg = scratch_dir / "probe-xdg"
    probe_home.mkdir(parents=True, exist_ok=True)
    probe_xdg.mkdir(parents=True, exist_ok=True)
    probe_env = os.environ.copy()
    for marker in AGENT_ENV_MARKERS:
        probe_env.pop(marker, None)
    probe_env["HOME"] = str(probe_home)
    probe_env["USERPROFILE"] = str(probe_home)
    probe_env["XDG_CONFIG_HOME"] = str(probe_xdg)
    probe_env["LATHE_CREDENTIAL_STORAGE"] = "file"
    v_code, v_out, v_err = run_cmd(
        [str(bin_path), "__lathe", "verify", "--json"],
        cwd=str(probe_home),
        env=probe_env,
        timeout=45,
    )
    try:
        v_json = json.loads(v_out)
        if isinstance(v_json, dict) and "ok" in v_json:
            result["verify_supported"] = True
            result["verify_ok"] = bool(v_json.get("ok"))
            prov = v_json.get("provenance") if isinstance(v_json.get("provenance"), dict) else {}
            result["verify_schema_version"] = prov.get("schema_version")
            result["verify_catalog_schema_version"] = prov.get("catalog_schema_version")
            sources = prov.get("sources") if isinstance(prov.get("sources"), list) else []
            result["verify_sources_count"] = len(sources)
            checks = v_json.get("checks") if isinstance(v_json.get("checks"), list) else []
            result["verify_failed_checks"] = [
                {"name": c.get("name", ""), "error": c.get("error", "")}
                for c in checks
                if isinstance(c, dict) and not c.get("ok")
            ]
        else:
            result["verify_error"] = (v_err or v_out).strip()[:300]
    except ValueError:
        result["verify_error"] = (v_err or v_out).strip()[:300]
    if v_code != 0 and result["verify_ok"] is None:
        result["verify_ok"] = False
    c_code, c_out, _ = run_cmd(
        [str(bin_path), "commands", "--include-hidden", "--json"],
        cwd=str(probe_home),
        env=probe_env,
        timeout=30,
    )
    if c_code != 0:
        c_code, c_out, _ = run_cmd(
            [str(bin_path), "commands", "--json"],
            cwd=str(probe_home),
            env=probe_env,
            timeout=30,
        )
    if c_code == 0:
        try:
            c_json = json.loads(c_out)
            if isinstance(c_json, dict) and isinstance(c_json.get("commands"), list):
                result["catalog_loaded"] = True
                result["catalog_schema_version"] = c_json.get("catalog_schema_version")
                result["catalog_commands"] = c_json["commands"]
                result["catalog_command_count"] = len(c_json["commands"])
                cli_obj = c_json.get("cli") if isinstance(c_json.get("cli"), dict) else {}
                caps = cli_obj.get("capabilities")
                result["catalog_capabilities"] = caps if isinstance(caps, list) else []
        except ValueError:
            pass
    h_code, h_out, _ = run_cmd(
        [str(bin_path), "--help"], cwd=str(probe_home), env=probe_env, timeout=20
    )
    if h_code == 0:
        help_roots = parse_help_root_commands(h_out)
        result["help_root_commands"] = help_roots
        if result["catalog_loaded"]:
            catalog_roots = set()
            for entry in result["catalog_commands"]:
                path = entry.get("path")
                if isinstance(path, list) and path:
                    catalog_roots.add(str(path[0]))
                shortcuts = entry.get("shortcuts")
                if isinstance(shortcuts, list):
                    for sc in shortcuts:
                        if isinstance(sc, dict) and sc.get("use"):
                            catalog_roots.add(str(sc["use"]))
            result["uncataloged_root_commands"] = [
                tok
                for tok in help_roots
                if tok not in FRAMEWORK_ROOT_COMMANDS and tok not in catalog_roots
            ]
    return result
