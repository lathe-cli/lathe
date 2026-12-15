import re
from urllib.parse import urlsplit

from common import load_yaml_file, sanitize_url


def parse_go_mod(gomod_path):
    result = {
        "module_path": "",
        "go_version": "",
        "lathe_version": "",
        "has_tool_directive": False,
        "has_replace_lathe": False,
        "direct_kitup_requires": [],
    }
    if not gomod_path.is_file():
        return result
    lines = gomod_path.read_text(encoding="utf-8", errors="ignore").splitlines()
    in_tool_block = False
    in_require_block = False
    for raw_line in lines:
        line = raw_line.strip()
        if not line or line.startswith("//"):
            continue
        if line.startswith("module "):
            result["module_path"] = line.split()[1]
        elif line.startswith("go "):
            result["go_version"] = line.split()[1]
        elif line.startswith("replace ") and "github.com/lathe-cli/lathe" in line:
            result["has_replace_lathe"] = True
        elif line.startswith("tool ("):
            in_tool_block = True
        elif in_tool_block:
            if line == ")":
                in_tool_block = False
            elif line.split()[0] == "github.com/lathe-cli/lathe/cmd/lathe":
                result["has_tool_directive"] = True
        elif line.startswith("tool "):
            parts = line.split()
            if len(parts) >= 2 and parts[1] == "github.com/lathe-cli/lathe/cmd/lathe":
                result["has_tool_directive"] = True
        elif line.startswith("require ("):
            in_require_block = True
        elif in_require_block:
            if line == ")":
                in_require_block = False
            else:
                parse_require_line(line, result)
        elif line.startswith("require "):
            parse_require_line(line[len("require ") :].strip(), result)
    return result


def parse_require_line(line, result):
    indirect = "// indirect" in line
    code_part = line.split("//", 1)[0].strip()
    parts = code_part.split()
    if len(parts) < 2:
        return
    mod_path, mod_ver = parts[0], parts[1]
    if mod_path == "github.com/lathe-cli/lathe":
        result["lathe_version"] = mod_ver
    elif mod_path.startswith("github.com/lathe-cli/kitup/") and not indirect:
        result["direct_kitup_requires"].append(f"{mod_path} {mod_ver}")


def parse_makefile(mod_dir):
    makefile = mod_dir / "Makefile"
    info = {
        "exists": makefile.is_file(),
        "overlay_paths": [],
        "sources_paths": [],
        "manual_skill_symlink": False,
        "copies_cli_yaml": False,
        "uses_go_tool_lathe": False,
        "has_verify_search": False,
        "has_ldflags_version": False,
    }
    if not makefile.is_file():
        return info
    text = makefile.read_text(encoding="utf-8", errors="ignore")
    for match in re.finditer(r"-overlay\s+([A-Za-z0-9_./-]+)", text):
        val = match.group(1)
        if not val.startswith("$"):
            info["overlay_paths"].append(val)
    for match in re.finditer(r"-sources\s+([A-Za-z0-9_./-]+)", text):
        val = match.group(1)
        if not val.startswith("$"):
            info["sources_paths"].append(val)
    if re.search(r"ln\s+-s[^\n]*\.agents/skills", text):
        info["manual_skill_symlink"] = True
    if re.search(r"cp\s+cli\.yaml\s+cmd/", text):
        info["copies_cli_yaml"] = True
    if "go tool lathe" in text:
        info["uses_go_tool_lathe"] = True
    if "verify search" in text:
        info["has_verify_search"] = True
    if "-ldflags" in text and ("Version" in text or "version" in text):
        info["has_ldflags_version"] = True
    return info


def extract_manifest_info(mod_dir):
    root_manifest = mod_dir / "cli.yaml"
    cmd_manifests = sorted(mod_dir.glob("cmd/*/cli.yaml"))
    locations = []
    if root_manifest.is_file():
        locations.append(str(root_manifest.relative_to(mod_dir)))
    for path in cmd_manifests:
        locations.append(str(path.relative_to(mod_dir)))
    primary = (
        root_manifest
        if root_manifest.is_file()
        else (cmd_manifests[0] if cmd_manifests else None)
    )
    data = load_yaml_file(primary) if primary else {}
    duplicate = root_manifest.is_file() and len(cmd_manifests) > 0
    drifted = False
    if duplicate:
        root_bytes = root_manifest.read_bytes()
        for path in cmd_manifests:
            if path.read_bytes() != root_bytes:
                drifted = True
                break
    has_doc_go_embed = False
    for go_file in mod_dir.glob("*.go"):
        text = go_file.read_text(encoding="utf-8", errors="ignore")
        if "//go:embed cli.yaml" in text:
            has_doc_go_embed = True
            break
    cli_section = data.get("cli") if isinstance(data.get("cli"), dict) else {}
    auth_section = data.get("auth") if isinstance(data.get("auth"), dict) else {}
    skill_section = data.get("skill") if isinstance(data.get("skill"), dict) else {}
    update_section = data.get("update") if isinstance(data.get("update"), dict) else {}
    contexts_section = data.get("contexts") if isinstance(data.get("contexts"), dict) else {}
    workflow_section = data.get("workflow") if isinstance(data.get("workflow"), dict) else {}
    include_cfg = skill_section.get("include")
    replaced_core_files = []
    if isinstance(include_cfg, dict):
        files_map = include_cfg.get("files") if isinstance(include_cfg.get("files"), dict) else {}
        for filename, policy in files_map.items():
            if policy == "replace" and filename in ("SKILL.md", "references/catalog.md"):
                replaced_core_files.append(filename)
    return {
        "primary_path": str(primary.relative_to(mod_dir)) if primary else "",
        "locations": locations,
        "duplicate_manifests": duplicate,
        "manifests_drifted": drifted,
        "has_doc_go_embed": has_doc_go_embed,
        "cli_name": cli_section.get("name", ""),
        "command_path": cli_section.get("command_path", "auto"),
        "default_output": cli_section.get("default_output", ""),
        "has_auth": bool(auth_section),
        "auth_default_type": auth_section.get("default_type", ""),
        "auth_login_type": (
            auth_section.get("login", {}).get("type", "")
            if isinstance(auth_section.get("login"), dict)
            else ""
        ),
        "has_auth_validate": bool(auth_section.get("validate")),
        "contexts": sorted(contexts_section.keys()),
        "skill_root": skill_section.get("root", "skills") if "root" in skill_section else "skills",
        "skill_bundle": bool(skill_section.get("bundle", False)),
        "has_skill_include": bool(include_cfg),
        "replaced_core_skill_files": sorted(replaced_core_files),
        "has_update_github": isinstance(update_section.get("github"), dict),
        "workflow_count": (
            len(workflow_section.get("commands", []))
            if isinstance(workflow_section.get("commands"), (list, dict))
            else 0
        ),
    }


def hostname_has_path(hostname):
    if not hostname or not isinstance(hostname, str):
        return False
    value = hostname.strip()
    if "://" in value:
        parts = urlsplit(value)
        return bool(parts.path.strip("/"))
    return "/" in value.strip("/")


def extract_sources_info(mod_dir, makefile_info):
    candidates = [mod_dir / "specs" / "sources.yaml"]
    for rel in makefile_info.get("sources_paths", []):
        candidates.append(mod_dir / rel)
    sources_path = next((p for p in candidates if p.is_file()), None)
    if not sources_path:
        return {"path": "", "sources": [], "local_spec_files": []}
    data = load_yaml_file(sources_path)
    raw_sources = data.get("sources") if isinstance(data.get("sources"), dict) else {}
    sources = []
    local_spec_files = []
    for src_id, cfg in sorted(raw_sources.items()):
        if not isinstance(cfg, dict):
            continue
        backend = str(cfg.get("backend", ""))
        default_host = sanitize_url(str(cfg.get("default_hostname", "") or ""))
        kind = "local" if cfg.get("local_path") else "git"
        oa3 = cfg.get("openapi3") if isinstance(cfg.get("openapi3"), dict) else {}
        sw = cfg.get("swagger") if isinstance(cfg.get("swagger"), dict) else {}
        gql = cfg.get("graphql") if isinstance(cfg.get("graphql"), dict) else {}
        if kind == "local":
            base_dir = (sources_path.parent / str(cfg.get("local_path"))).resolve()
            spec_list = oa3.get("files", []) if backend == "openapi3" else sw.get("files", [])
            if isinstance(spec_list, list):
                for rel_spec in spec_list:
                    spec_file = (base_dir / str(rel_spec)).resolve()
                    if spec_file.is_file():
                        local_spec_files.append(
                            {"source": src_id, "backend": backend, "path": str(spec_file)}
                        )
        sources.append(
            {
                "id": src_id,
                "backend": backend,
                "display_name": str(cfg.get("display_name", "") or ""),
                "kind": kind,
                "default_hostname": default_host,
                "has_path_in_default_hostname": hostname_has_path(default_host),
                "has_base_path": "base_path" in cfg and cfg.get("base_path") is not None,
                "has_openapi3_expose": bool(oa3.get("expose")),
                "has_openapi3_tag_groups": bool(oa3.get("tag_groups")),
                "has_graphql_groups": bool(gql.get("groups")),
            }
        )
    return {
        "path": str(sources_path.relative_to(mod_dir)),
        "sources": sources,
        "local_spec_files": local_spec_files,
    }
