from common import semver_lt
from opportunities import collect_scenario_opportunities
from signals import analyze_catalog_signals


def evaluate_module(mod_info, baseline):
    gomod = mod_info["go_mod"]
    manifest = mod_info["manifest"]
    sources = mod_info["sources"]
    overlays = mod_info["overlays"]
    generated = mod_info["generated"]
    repo_scan = mod_info["repo_scan"]
    makefile = mod_info["makefile"]
    probes = mod_info["probes"]
    is_recipe = mod_info["kind"] == "recipe"

    static_schemas = generated.get("schema_versions", [])
    mounted_schemas = generated.get("mounted_schema_versions", []) or static_schemas
    target_schema = probes.get("verify_schema_version")
    if target_schema is None and mounted_schemas:
        target_schema = min(mounted_schemas)
    baseline_schema = baseline.get("schema_version")
    schema_lag = (
        baseline_schema - target_schema
        if baseline_schema is not None and target_schema is not None
        else None
    )
    lathe_version = gomod.get("lathe_version", "")
    signals = analyze_catalog_signals(
        probes.get("catalog_commands", []), generated, sources, overlays
    )

    priority_repairs = collect_priority_repairs(
        gomod,
        manifest,
        sources,
        overlays,
        generated,
        repo_scan,
        makefile,
        probes,
        signals,
        mounted_schemas,
        static_schemas,
        target_schema,
        lathe_version,
        is_recipe,
    )
    backends = {s.get("backend") for s in sources.get("sources", [])}
    zero_config_upgrades = collect_zero_config_upgrades(
        baseline,
        manifest,
        generated,
        signals,
        backends,
        target_schema,
        lathe_version,
    )
    scenario_opportunities = collect_scenario_opportunities(
        manifest,
        sources,
        overlays,
        repo_scan,
        makefile,
        probes,
        signals,
        is_recipe,
    )
    tier, label_zh = compute_rating(
        priority_repairs,
        scenario_opportunities,
        schema_lag,
        gomod,
        manifest,
        is_recipe,
    )
    return {
        "module_dir": mod_info["rel_dir"],
        "kind": mod_info["kind"],
        "cli_name": manifest.get("cli_name") or gomod.get("module_path", ""),
        "rating": {
            "tier": tier,
            "label_zh": label_zh,
            "floor_note": "Minimum rating is Baseline (合格). Contract or build issues appear separately under priority_repairs.",
        },
        "version_gap": {
            "target_lathe_version": lathe_version,
            "target_schema_version": target_schema,
            "target_catalog_schema_version": probes.get("catalog_schema_version")
            or probes.get("verify_catalog_schema_version"),
            "baseline_latest_tag": baseline.get("latest_tag"),
            "baseline_latest_stable_tag": baseline.get("latest_stable_tag"),
            "baseline_schema_version": baseline.get("schema_version"),
            "baseline_catalog_schema_version": baseline.get("catalog_schema_version"),
            "schema_lag": schema_lag,
        },
        "runtime_verification": {
            "attempted": probes.get("attempted"),
            "built": probes.get("built"),
            "verify_supported": probes.get("verify_supported"),
            "verify_ok": probes.get("verify_ok"),
            "catalog_command_count": probes.get("catalog_command_count"),
            "help_root_commands": probes.get("help_root_commands"),
            "uncataloged_root_commands": probes.get("uncataloged_root_commands"),
        },
        "priority_repairs": priority_repairs,
        "zero_config_upgrades": zero_config_upgrades,
        "scenario_opportunities": scenario_opportunities,
        "facts": {
            "go_mod": gomod,
            "manifest": manifest,
            "sources_count": len(sources.get("sources", [])),
            "backends": sorted(backends),
            "overlays_dir": overlays.get("dir"),
            "overlay_files_count": len(overlays.get("files", [])),
            "generated_has_provenance": generated.get("has_source_provenance"),
            "uses_mount_modules_alias": repo_scan.get("uses_mount_modules_alias"),
        },
    }


def collect_priority_repairs(
    gomod,
    manifest,
    sources,
    overlays,
    generated,
    repo_scan,
    makefile,
    probes,
    signals,
    mounted_schemas,
    static_schemas,
    target_schema,
    lathe_version,
    is_recipe,
):
    repairs = []
    if probes.get("attempted") and not probes.get("built"):
        repairs.append(
            {
                "id": "build_or_verify_failed",
                "title": "CLI build failed in isolated verification",
                "evidence": probes.get("build_error", "go build failed"),
                "action": "Fix the Go build or module mismatch before upgrading Lathe.",
            }
        )
    elif probes.get("built") and probes.get("verify_ok") is False:
        repairs.append(
            {
                "id": "build_or_verify_failed",
                "title": "__lathe verify --json failed",
                "evidence": probes.get("verify_failed_checks") or probes.get("verify_error"),
                "action": "Resolve the failing __lathe verify checks and regenerate outputs.",
            }
        )
    if len(mounted_schemas) > 1 or generated.get("stale_generated_files"):
        repairs.append(
            {
                "id": "mixed_generated_schemas",
                "title": "Generated packages contain stale or mismatched SchemaVersion files",
                "evidence": {
                    "mounted_schema_versions": mounted_schemas,
                    "all_schema_versions": static_schemas,
                    "stale_unmounted_files": generated.get("stale_generated_files", []),
                },
                "action": "Remove orphaned packages under internal/generated/ and run lathe codegen across all sources with one pinned lathe binary.",
            }
        )
    uncataloged = probes.get("uncataloged_root_commands", [])
    add_calls = repo_scan.get("handwritten_add_command", [])
    if uncataloged:
        repairs.append(
            {
                "id": "uncataloged_custom_commands",
                "title": "Hand-written Cobra commands are missing from the runtime catalog",
                "evidence": {
                    "uncataloged_root_commands": uncataloged,
                    "source_calls": add_calls[:6],
                },
                "action": "Upgrade to CatalogSchemaVersion 33+ and register custom commands or overrides with lathe.WithCommands and runtime.RegisterCustom so agents discover them via commands --json and search.",
            }
        )
    elif add_calls and not repo_scan.get("uses_custom_registration") and not probes.get("catalog_loaded"):
        repairs.append(
            {
                "id": "uncataloged_custom_commands",
                "title": "Non-generated Go code calls AddCommand without Lathe custom registration",
                "evidence": add_calls[:6],
                "action": "Register custom leaves with lathe.WithCommands or runtime.RegisterCustom so they appear in commands --json and search.",
            }
        )
    if not is_recipe and not gomod.get("has_tool_directive"):
        ev = "go.mod lacks tool github.com/lathe-cli/lathe/cmd/lathe"
        if repo_scan.get("uses_tools_go"):
            ev += " (uses legacy tools.go instead)"
        repairs.append(
            {
                "id": "missing_go_tool_pin",
                "title": "Generator binary is not pinned via go.mod tool directive",
                "evidence": ev,
                "action": "Add `tool github.com/lathe-cli/lathe/cmd/lathe` to go.mod and run `go tool lathe` in local builds and CI.",
            }
        )
    path_host_sources = [
        {"source": s["id"], "default_hostname": s["default_hostname"], "backend": s["backend"]}
        for s in sources.get("sources", [])
        if s.get("has_path_in_default_hostname")
    ]
    if path_host_sources:
        repairs.append(
            {
                "id": "hostname_contains_path_prefix",
                "title": "specs/sources.yaml embeds URL path prefixes in default_hostname",
                "evidence": path_host_sources,
                "action": "Keep default_hostname as an origin without path prefixes and move OpenAPI or Swagger server prefixes into sources.<name>.base_path.",
            }
        )
    ephemeral_skill = (
        str(manifest.get("skill_root", "")).startswith(".cache")
        and bool(repo_scan.get("manual_kitup_files"))
    )
    if manifest.get("replaced_core_skill_files") or ephemeral_skill:
        ev = {}
        if manifest.get("replaced_core_skill_files"):
            ev["replaced_core_files"] = manifest["replaced_core_skill_files"]
        if ephemeral_skill:
            ev["ephemeral_skill_root"] = manifest.get("skill_root")
            ev["manual_kitup_files"] = repo_scan.get("manual_kitup_files")
        repairs.append(
            {
                "id": "skill_protocol_replaced_or_ephemeral",
                "title": "Generated Skill protocol is overwritten or assembled outside Lathe skill.bundle",
                "evidence": ev,
                "action": "Use skill.bundle: true with append or module-level skill.include policies so future Lathe agent protocol updates flow into the Skill.",
            }
        )
    if manifest.get("duplicate_manifests"):
        repairs.append(
            {
                "id": "duplicate_cli_manifest",
                "title": "cli.yaml is duplicated in root and cmd/<cli>/cli.yaml",
                "evidence": {
                    "locations": manifest.get("locations"),
                    "drifted": manifest.get("manifests_drifted"),
                    "makefile_copies_cli_yaml": makefile.get("copies_cli_yaml"),
                },
                "action": "Keep one root cli.yaml embedded through a root doc.go (//go:embed cli.yaml) and pass it into lathe.RunOptions.Manifest.",
            }
        )
    if overlays.get("invalid_set_literals"):
        repairs.append(
            {
                "id": "invalid_set_json_literal_in_examples",
                "title": "Overlay examples pass JSON array or object literals to --set",
                "evidence": overlays["invalid_set_literals"][:5],
                "action": "Current Lathe treats non-empty [...] and {...} on --set as plain strings and rejects them in static body validation. Enable body: {flags: true} or use indexed --set key[0]=val or --file.",
            }
        )
    if (
        signals.get("has_page_pagination")
        and (
            (target_schema is not None and target_schema < 26)
            or (lathe_version and semver_lt(lathe_version, "0.9.0-rc.3"))
        )
    ):
        repairs.append(
            {
                "id": "broken_page_pagination_on_old_lathe",
                "title": "Page-number pagination (--all) is affected by pre-v0.9 offset bug",
                "evidence": {
                    "current_schema": target_schema,
                    "lathe_version": lathe_version,
                    "sample_commands": signals.get("page_pagination_examples", []),
                },
                "action": "Upgrade Lathe past #281 (v0.9.0-rc.3+ / SchemaVersion 26+) and regenerate so --all advances page=1 -> 2 instead of jumping by item count.",
            }
        )
    return repairs


def collect_zero_config_upgrades(
    baseline, manifest, generated, signals, backends, target_schema, lathe_version
):
    feature_flags = {
        "always": True,
        "has_auth": bool(manifest.get("has_auth")),
        "has_openapi3": "openapi3" in backends,
        "has_proto": "proto" in backends,
        "has_pagination": bool(signals.get("has_pagination")),
        "missing_provenance": generated.get("exists") and not generated.get("has_source_provenance"),
        "has_skill_bundle": bool(manifest.get("skill_bundle")),
    }
    upgrades = []
    for cap in baseline["capabilities"].get("zero_config_upgrades", []):
        cond = cap.get("applies_when", "always")
        if not feature_flags.get(cond, False):
            continue
        min_schema = cap.get("min_schema")
        min_ver = cap.get("min_version")
        behind = False
        if target_schema is not None and min_schema is not None and target_schema < min_schema:
            behind = True
        elif lathe_version and min_ver and semver_lt(lathe_version, min_ver):
            behind = True
        if behind:
            upgrades.append(
                {
                    "id": cap["id"],
                    "title": cap["title"],
                    "introduced_schema": min_schema,
                    "introduced_version": min_ver,
                    "benefit": cap["benefit"],
                }
            )
    return upgrades


def compute_rating(priority_repairs, scenario_opportunities, schema_lag, gomod, manifest, is_recipe):
    repair_ids = {r["id"] for r in priority_repairs}
    if (
        len(priority_repairs) == 0
        and schema_lag is not None
        and schema_lag <= 2
        and (gomod.get("has_tool_directive") or is_recipe)
        and (manifest.get("skill_bundle") or is_recipe)
        and len(scenario_opportunities) <= 1
    ):
        return "Strong", "优秀"
    if (
        "build_or_verify_failed" not in repair_ids
        and "uncataloged_custom_commands" not in repair_ids
        and len(priority_repairs) <= 1
        and (schema_lag is None or schema_lag <= 10)
        and (gomod.get("has_tool_directive") or is_recipe)
    ):
        return "Good", "良好"
    return "Baseline", "合格"
