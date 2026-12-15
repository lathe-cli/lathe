import argparse
import json
import shutil
import sys
from pathlib import Path

from common import (
    acquire_target,
    create_scratch_dir,
    discover_lathe_modules,
    read_lathe_baseline,
)
from evaluate import evaluate_module
from inspect_code import (
    extract_generated_info,
    extract_overlays_info,
    scan_go_and_repo_files,
)
from inspect_config import (
    extract_manifest_info,
    extract_sources_info,
    parse_go_mod,
    parse_makefile,
)
from probe_runtime import empty_probe_result, run_runtime_probes


def parse_args():
    parser = argparse.ArgumentParser()
    parser.add_argument("target")
    parser.add_argument("--subpath", default="")
    parser.add_argument(
        "--lathe-repo",
        default=str(Path(__file__).resolve().parents[4]),
    )
    parser.add_argument("--static-only", action="store_true")
    parser.add_argument("--format", choices=("json", "markdown"), default="json")
    return parser.parse_args()


def render_markdown(report):
    lines = []
    target_label = report["target"]["owner_repo"] or report["target"]["input"]
    lines.append(f"# Lathe Audit: {target_label}")
    lines.append("")
    lines.append(
        f"- Reference Lathe: `{report['baseline']['latest_tag']}` "
        f"(stable `{report['baseline']['latest_stable_tag']}`, "
        f"Schema `{report['baseline']['schema_version']}`, "
        f"Catalog `{report['baseline']['catalog_schema_version']}`)"
    )
    if report["target"].get("head_sha"):
        lines.append(f"- Target HEAD: `{report['target']['head_sha'][:12]}`")
    lines.append("")
    for mod in report["modules"]:
        vg = mod["version_gap"]
        lines.append(f"## Module `{mod['cli_name']}` (`{mod['module_dir']}`)")
        lines.append("")
        lines.append(
            f"- Rating: `{mod['rating']['tier']}` ({mod['rating']['label_zh']})"
        )
        lines.append(
            f"- Version / Schema: `{vg['target_lathe_version'] or 'n/a'}` / "
            f"Schema `{vg['target_schema_version']}` "
            f"(lag `{vg['schema_lag']}`)"
        )
        rv = mod["runtime_verification"]
        lines.append(
            f"- Runtime probe: built=`{rv['built']}`, "
            f"verify_ok=`{rv['verify_ok']}`, "
            f"catalog_commands=`{rv['catalog_command_count']}`"
        )
        lines.append("")
        lines.append("### Priority Repairs")
        if not mod["priority_repairs"]:
            lines.append("- None")
        else:
            for item in mod["priority_repairs"]:
                lines.append(f"- `{item['id']}`: {item['title']} — {item['action']}")
        lines.append("")
        lines.append("### Zero-Config Upgrade Gains")
        if not mod["zero_config_upgrades"]:
            lines.append("- None")
        else:
            for item in mod["zero_config_upgrades"]:
                lines.append(
                    f"- `{item['id']}` (schema {item['introduced_schema']}): {item['benefit']}"
                )
        lines.append("")
        lines.append("### Scenario-Matched Opportunities")
        if not mod["scenario_opportunities"]:
            lines.append("- None")
        else:
            for item in mod["scenario_opportunities"]:
                lines.append(f"- `{item['id']}`: {item['title']} — {item['suggestion']}")
        lines.append("")
    return "\n".join(lines)


def main():
    args = parse_args()
    scratch_dir = create_scratch_dir()
    try:
        baseline = read_lathe_baseline(args.lathe_repo)
        target_info = acquire_target(args.target, args.subpath, scratch_dir)
        modules = discover_lathe_modules(target_info["repo_dir"], target_info["subpath"])
        if not modules:
            err_payload = {
                "ok": False,
                "error": "no_lathe_module_found",
                "target": target_info["owner_repo"] or target_info["input"],
                "subpath": target_info["subpath"],
            }
            print(json.dumps(err_payload, indent=2, ensure_ascii=False))
            return 2
        evaluated = []
        for mod in modules:
            mod_dir = mod["dir"]
            rel_dir = (
                str(mod_dir.relative_to(target_info["repo_dir"]))
                if mod_dir != target_info["repo_dir"]
                else "."
            )
            gomod = parse_go_mod(mod_dir / "go.mod")
            makefile = parse_makefile(mod_dir)
            manifest = extract_manifest_info(mod_dir)
            sources = extract_sources_info(mod_dir, makefile)
            overlays = extract_overlays_info(mod_dir, makefile)
            generated = extract_generated_info(mod_dir)
            repo_scan = scan_go_and_repo_files(mod_dir, target_info["repo_dir"])
            if args.static_only or mod["kind"] != "go_module":
                probes = empty_probe_result()
            else:
                probes = run_runtime_probes(
                    mod_dir,
                    gomod,
                    manifest,
                    repo_scan,
                    scratch_dir,
                    target_info["is_local"],
                )
            mod_record = {
                "rel_dir": rel_dir,
                "kind": mod["kind"],
                "go_mod": gomod,
                "makefile": makefile,
                "manifest": manifest,
                "sources": sources,
                "overlays": overlays,
                "generated": generated,
                "repo_scan": repo_scan,
                "probes": probes,
            }
            evaluated.append(evaluate_module(mod_record, baseline))
        report = {
            "ok": True,
            "baseline": {
                "head": baseline["head"],
                "latest_tag": baseline["latest_tag"],
                "latest_stable_tag": baseline["latest_stable_tag"],
                "schema_version": baseline["schema_version"],
                "catalog_schema_version": baseline["catalog_schema_version"],
            },
            "target": {
                "input": target_info["input"],
                "owner_repo": target_info["owner_repo"],
                "is_local": target_info["is_local"],
                "head_sha": target_info["head_sha"],
                "subpath": target_info["subpath"],
            },
            "modules": evaluated,
        }
        if args.format == "markdown":
            print(render_markdown(report))
        else:
            print(json.dumps(report, indent=2, ensure_ascii=False))
        return 0
    except Exception as exc:
        print(
            json.dumps(
                {"ok": False, "error": "audit_failed", "detail": str(exc)},
                indent=2,
                ensure_ascii=False,
            )
        )
        return 1
    finally:
        shutil.rmtree(scratch_dir, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
