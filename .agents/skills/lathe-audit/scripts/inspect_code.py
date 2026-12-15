import os
import re
from collections import defaultdict
from pathlib import Path

from common import (
    PAGINATION_PARAM_NAMES,
    PRUNED_DIRS,
    SET_JSON_LITERAL_RE,
    load_yaml_file,
)


def extract_overlays_info(mod_dir, makefile_info):
    candidate_dirs = []
    for rel in makefile_info.get("overlay_paths", []):
        candidate_dirs.append(mod_dir / rel)
    for rel in ("overlays", "internal/overlay", "internal/overlays"):
        candidate_dirs.append(mod_dir / rel)
    overlay_dir = next((p for p in candidate_dirs if p.is_dir()), None)
    info = {
        "dir": str(overlay_dir.relative_to(mod_dir)) if overlay_dir else "",
        "files": [],
        "ignore_by_source": {},
        "defaults_pagination_files": [],
        "repeated_pagination_params": {},
        "page_param_commands": [],
        "search_terms_count": 0,
        "body_flags_commands": [],
        "shortcuts_count": 0,
        "body_preset_shortcuts_count": 0,
        "resolve_count": 0,
        "context_binding_count": 0,
        "default_columns_count": 0,
        "column_formats_count": 0,
        "known_errors_count": 0,
        "invalid_set_literals": [],
    }
    if not overlay_dir:
        return info
    files = sorted(
        p for p in overlay_dir.iterdir() if p.is_file() and p.suffix in (".yaml", ".yml")
    )
    for path in files:
        rel_path = str(path.relative_to(mod_dir))
        source_key = path.stem
        info["files"].append(rel_path)
        data = load_yaml_file(path)
        defaults = data.get("defaults") if isinstance(data.get("defaults"), dict) else {}
        if defaults.get("pagination"):
            info["defaults_pagination_files"].append(rel_path)
        commands = data.get("commands") if isinstance(data.get("commands"), dict) else {}
        ignore_count = 0
        pagination_cmds = defaultdict(list)
        for cmd_key, cmd_cfg in commands.items():
            if not isinstance(cmd_cfg, dict):
                continue
            if cmd_cfg.get("ignore") is True:
                ignore_count += 1
            if isinstance(cmd_cfg.get("search_terms"), list) and cmd_cfg["search_terms"]:
                info["search_terms_count"] += 1
            body = cmd_cfg.get("body") if isinstance(cmd_cfg.get("body"), dict) else {}
            if body.get("flags") is True:
                info["body_flags_commands"].append(f"{source_key}:{cmd_key}")
            shortcuts = cmd_cfg.get("shortcuts") if isinstance(cmd_cfg.get("shortcuts"), list) else []
            for sc in shortcuts:
                if isinstance(sc, dict):
                    info["shortcuts_count"] += 1
                    if isinstance(sc.get("body"), dict) and sc["body"]:
                        info["body_preset_shortcuts_count"] += 1
            context_cfg = cmd_cfg.get("context") if isinstance(cmd_cfg.get("context"), dict) else {}
            if context_cfg.get("set_on_success"):
                info["context_binding_count"] += 1
            output_cfg = cmd_cfg.get("output") if isinstance(cmd_cfg.get("output"), dict) else {}
            if output_cfg.get("default_columns"):
                info["default_columns_count"] += 1
            if output_cfg.get("column_formats"):
                info["column_formats_count"] += 1
            if isinstance(cmd_cfg.get("known_errors"), list) and cmd_cfg["known_errors"]:
                info["known_errors_count"] += 1
            params = cmd_cfg.get("params") if isinstance(cmd_cfg.get("params"), dict) else {}
            for p_name, p_cfg in params.items():
                if not isinstance(p_cfg, dict):
                    continue
                if p_cfg.get("resolve"):
                    info["resolve_count"] += 1
                if p_cfg.get("context"):
                    info["context_binding_count"] += 1
                p_low = str(p_name).lower()
                if p_low in PAGINATION_PARAM_NAMES:
                    pagination_cmds[str(p_name)].append(str(cmd_key))
                if p_low == "page":
                    info["page_param_commands"].append(f"{source_key}:{cmd_key}")
            example_texts = []
            if isinstance(cmd_cfg.get("example"), str):
                example_texts.append(cmd_cfg["example"])
            if isinstance(cmd_cfg.get("examples"), list):
                for item in cmd_cfg["examples"]:
                    if isinstance(item, dict) and isinstance(item.get("command"), str):
                        example_texts.append(item["command"])
                    elif isinstance(item, str):
                        example_texts.append(item)
            for ex_text in example_texts:
                for match in SET_JSON_LITERAL_RE.finditer(ex_text):
                    info["invalid_set_literals"].append(
                        {
                            "file": rel_path,
                            "command": str(cmd_key),
                            "snippet": match.group(0),
                        }
                    )
        if ignore_count > 0:
            info["ignore_by_source"][source_key] = ignore_count
        repeated = {
            k: {"count": len(v), "samples": v[:5]}
            for k, v in pagination_cmds.items()
            if len(v) >= 2
        }
        if repeated and rel_path not in info["defaults_pagination_files"]:
            info["repeated_pagination_params"][rel_path] = repeated
    return info


def extract_generated_info(mod_dir):
    gen_dir = mod_dir / "internal" / "generated"
    info = {
        "exists": gen_dir.is_dir(),
        "schema_versions": [],
        "mounted_schema_versions": [],
        "stale_generated_files": [],
        "has_source_provenance": False,
        "uses_skillbundle_pkg": False,
        "uses_legacy_kitup_in_generated": False,
        "static_flat_body_candidates": [],
    }
    if not gen_dir.is_dir():
        return info
    schemas = set()
    mounted_schemas = set()
    modules_gen_text = ""
    modules_gen = gen_dir / "modules_gen.go"
    if modules_gen.is_file():
        modules_gen_text = modules_gen.read_text(encoding="utf-8", errors="ignore")
        info["has_source_provenance"] = "AttachSourceProvenance" in modules_gen_text
        info["uses_skillbundle_pkg"] = "github.com/lathe-cli/lathe/pkg/skillbundle" in modules_gen_text
        info["uses_legacy_kitup_in_generated"] = "github.com/lathe-cli/kitup/go-cobra" in modules_gen_text
    for gen_file in sorted(gen_dir.glob("*/*_gen.go")):
        text = gen_file.read_text(encoding="utf-8", errors="ignore")
        service = gen_file.parent.name
        is_mounted = (
            not modules_gen_text
            or f"/internal/generated/{service}\"" in modules_gen_text
        )
        file_schemas = [
            int(match.group(1))
            for match in re.finditer(r"const\s+generatedSchemaVersion\s*=\s*(\d+)", text)
        ]
        for sv in file_schemas:
            schemas.add(sv)
            if is_mounted:
                mounted_schemas.add(sv)
        if not is_mounted:
            info["stale_generated_files"].append(
                {
                    "file": str(gen_file.relative_to(mod_dir)),
                    "schema_versions": file_schemas,
                }
            )
            continue
        for block in text.split("OperationID:")[1:]:
            op_match = re.match(r'\s*"([^"]+)"', block)
            method_match = re.search(r'Method:\s*"([^"]+)"', block[:400])
            path_match = re.search(r'PathTpl:\s*"([^"]+)"', block[:500])
            if path_match and path_match.group(1) == "/graphql":
                continue
            body_match = re.search(
                r'MediaType:\s*"application/json".*?Properties:\s*map\[string\]\*runtime\.SchemaSpec\{([^\n]+)\}',
                block[:2000],
                re.DOTALL,
            )
            if op_match and method_match and method_match.group(1) in ("POST", "PUT", "PATCH") and body_match:
                props_raw = body_match.group(1)
                prop_types = re.findall(r'"([^"]+)":\s*&runtime\.SchemaSpec\{Type:\s*"([^"]+)"', props_raw)
                scalar_props = [
                    name
                    for name, ptype in prop_types
                    if ptype in ("string", "integer", "number", "boolean", "array")
                ]
                if scalar_props and len(prop_types) <= 12:
                    info["static_flat_body_candidates"].append(
                        {
                            "service": service,
                            "operation_id": op_match.group(1),
                            "method": method_match.group(1),
                            "path": path_match.group(1) if path_match else "",
                            "properties": scalar_props[:6],
                        }
                    )
    info["schema_versions"] = sorted(schemas)
    info["mounted_schema_versions"] = sorted(mounted_schemas)
    return info


def scan_go_and_repo_files(mod_dir, repo_dir):
    info = {
        "uses_lathe_run": False,
        "uses_lathe_new_app": False,
        "uses_mount_modules_alias": False,
        "uses_custom_registration": False,
        "uses_tools_go": False,
        "handwritten_add_command": [],
        "custom_multipart_files": [],
        "manual_kitup_files": [],
        "has_find_catalog_test": False,
        "has_search_cases": False,
        "has_bench_dir": (mod_dir / "bench").is_dir() or (repo_dir / "bench").is_dir(),
        "has_release_artifacts": False,
        "cmd_dirs": [],
    }
    cmd_root = mod_dir / "cmd"
    if cmd_root.is_dir():
        for child in sorted(cmd_root.iterdir()):
            if child.is_dir() and any(child.glob("*.go")):
                info["cmd_dirs"].append(child.name)
    for root, dirs, files in os.walk(mod_dir):
        dirs[:] = sorted(d for d in dirs if d not in PRUNED_DIRS)
        rel_root = Path(root).relative_to(mod_dir)
        if rel_root.parts[:2] == ("internal", "generated"):
            dirs[:] = []
            continue
        for fname in sorted(files):
            fpath = Path(root) / fname
            rel_path = str(fpath.relative_to(mod_dir))
            if fname.endswith("_test.go"):
                text = fpath.read_text(encoding="utf-8", errors="ignore")
                if "FindCatalogCommand" in text:
                    info["has_find_catalog_test"] = True
                continue
            if fname.endswith(".go"):
                text = fpath.read_text(encoding="utf-8", errors="ignore")
                if "github.com/lathe-cli/lathe/cmd/lathe" in text and "//go:build tools" in text:
                    info["uses_tools_go"] = True
                if "lathe.Run(" in text:
                    info["uses_lathe_run"] = True
                if "lathe.NewApp(" in text:
                    info["uses_lathe_new_app"] = True
                if "generated.MountModules" in text:
                    info["uses_mount_modules_alias"] = True
                if "lathe.WithCommands(" in text or "runtime.RegisterCustom(" in text:
                    info["uses_custom_registration"] = True
                if '"mime/multipart"' in text:
                    info["custom_multipart_files"].append(rel_path)
                if "NewSkillCommand(" in text:
                    info["manual_kitup_files"].append(rel_path)
                for idx, line in enumerate(text.splitlines(), 1):
                    if re.search(r"\b\w+\.AddCommand\s*\(", line):
                        info["handwritten_add_command"].append(
                            {"file": rel_path, "line": idx, "code": line.strip()}
                        )
    for search_root in {mod_dir, repo_dir}:
        if any(
            (search_root / p).is_file()
            for p in ("tests/search.yaml", "tests/search.yml", "tests/search.json")
        ):
            info["has_search_cases"] = True
        if any(
            (search_root / p).is_file()
            for p in (".goreleaser.yaml", ".goreleaser.yml")
        ):
            info["has_release_artifacts"] = True
        workflows_dir = search_root / ".github" / "workflows"
        if workflows_dir.is_dir():
            for wf in workflows_dir.glob("*.y*ml"):
                text = wf.read_text(encoding="utf-8", errors="ignore")
                if "verify search" in text:
                    info["has_search_cases"] = True
                if "goreleaser" in text or ("release" in wf.name.lower() and ".tar.gz" in text):
                    info["has_release_artifacts"] = True
    return info
