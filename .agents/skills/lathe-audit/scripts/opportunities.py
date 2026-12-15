def collect_scenario_opportunities(
    manifest, sources, overlays, repo_scan, makefile, probes, signals, is_recipe
):
    opportunities = []
    if not is_recipe and (
        not manifest.get("skill_bundle")
        or repo_scan.get("manual_kitup_files")
        or makefile.get("manual_skill_symlink")
    ):
        opportunities.append(
            {
                "id": "skill_bundle",
                "title": "Enable skill.bundle: true for built-in skill install and drift checks",
                "evidence": {
                    "skill_bundle": manifest.get("skill_bundle"),
                    "manual_kitup_files": repo_scan.get("manual_kitup_files"),
                    "makefile_manual_skill_symlink": makefile.get("manual_skill_symlink"),
                },
                "suggestion": "Set skill.bundle: true in cli.yaml so users can run <cli> skill install and <cli> skill status instead of manual symlinks or direct kitup wiring.",
            }
        )
    if signals.get("typed_body_candidates") and not overlays.get("body_flags_commands"):
        opportunities.append(
            {
                "id": "typed_body_flags",
                "title": "Enable typed JSON body flags (body: {flags: true}) for flat write commands",
                "evidence": signals["typed_body_candidates"][:4],
                "suggestion": "Add body: {flags: true} in overlays for flat JSON create/update commands so callers get typed flags, enum validation, and --<flag>-env/--<flag>-stdin for sensitive fields.",
            }
        )
    if signals.get("resolve_candidates") and overlays.get("resolve_count", 0) == 0:
        opportunities.append(
            {
                "id": "name_to_id_resolve",
                "title": "Add name-to-ID lookup (params.<id>.resolve) for list + by-ID resources",
                "evidence": signals["resolve_candidates"][:4],
                "suggestion": "Upgrade to SchemaVersion 27+ and bind params.<id>.resolve to the group's list GET operation so callers can pass name:<value> without looking up IDs first.",
            }
        )
    if signals.get("shortcut_body_candidates") and overlays.get("body_preset_shortcuts_count", 0) == 0:
        opportunities.append(
            {
                "id": "fixed_shortcut_bodies",
                "title": "Expose action shortcuts with fixed JSON bodies (shortcuts[].body)",
                "evidence": signals["shortcut_body_candidates"][:4],
                "suggestion": "Upgrade to SchemaVersion 27+ and add scope: group shortcuts with fixed body presets (for example enable/disable or close/reopen).",
            }
        )
    if signals.get("scope_flag_counts") and not manifest.get("contexts"):
        opportunities.append(
            {
                "id": "active_contexts",
                "title": "Configure active contexts for repeated scope parameters",
                "evidence": signals["scope_flag_counts"],
                "suggestion": "Declare contexts in cli.yaml and bind repeated scope flags via params.<name>.context so operators avoid repeating project, cluster, or workspace flags on every command.",
            }
        )
    if overlays.get("repeated_pagination_params"):
        opportunities.append(
            {
                "id": "pagination_defaults",
                "title": "Consolidate repeated pagination defaults with defaults.pagination",
                "evidence": overlays["repeated_pagination_params"],
                "suggestion": "Replace per-command page/pageSize/limit defaults in overlays with module-level defaults.pagination.",
            }
        )
    oa3_bulk_ignores = []
    for s in sources.get("sources", []):
        if s.get("backend") == "openapi3" and not s.get("has_openapi3_expose"):
            cnt = overlays.get("ignore_by_source", {}).get(s["id"], 0)
            if cnt >= 5:
                oa3_bulk_ignores.append({"source": s["id"], "ignore_count": cnt})
    if oa3_bulk_ignores:
        opportunities.append(
            {
                "id": "openapi3_expose_allowlist",
                "title": "Replace bulk ignore: true rules with specs/sources.yaml openapi3.expose",
                "evidence": oa3_bulk_ignores,
                "suggestion": "Switch OpenAPI 3 sources from per-command ignore: true blacklists to openapi3.expose (tags or operation_ids) so new internal endpoints are not exposed automatically.",
            }
        )
    if not signals.get("has_nested_groups") and (
        signals.get("max_groups_in_service", 0) >= 12
        or signals.get("max_commands_in_group", 0) >= 15
        or bool(signals.get("dotted_groups"))
    ):
        opportunities.append(
            {
                "id": "nested_resource_groups",
                "title": "Organize large or dotted command groups with nested group paths",
                "evidence": {
                    "max_groups_in_service": signals.get("max_groups_in_service", 0),
                    "total_groups": len(signals.get("group_counts", {})),
                    "max_commands_in_group": signals.get("max_commands_in_group", 0),
                    "dotted_groups": signals.get("dotted_groups", [])[:5],
                },
                "suggestion": "Upgrade to SchemaVersion 26+ and use slash-separated nested groups (group: parent/child or openapi3.tag_groups) to flatten crowded trees.",
            }
        )
    if repo_scan.get("custom_multipart_files"):
        opportunities.append(
            {
                "id": "native_multipart_and_binary",
                "title": "Evaluate replacing custom multipart/file client code with native Lathe support",
                "evidence": repo_scan["custom_multipart_files"],
                "suggestion": "Lathe SchemaVersion 20 and 22 natively generate typed multipart/form-data upload flags and atomic --output-file binary downloads.",
            }
        )
    if (
        not repo_scan.get("has_search_cases")
        and not makefile.get("has_verify_search")
        and (
            overlays.get("search_terms_count", 0) > 0
            or repo_scan.get("has_bench_dir")
            or probes.get("catalog_command_count", 0) >= 25
        )
    ):
        opportunities.append(
            {
                "id": "search_verification_gate",
                "title": "Add tests/search.yaml and lathe verify search in CI",
                "evidence": {
                    "catalog_command_count": probes.get("catalog_command_count", 0),
                    "search_terms_count": overlays.get("search_terms_count", 0),
                    "has_bench_dir": repo_scan.get("has_bench_dir"),
                },
                "suggestion": "Commit core user intents in tests/search.yaml and run lathe verify search in CI to prevent command discovery regressions.",
            }
        )
    if len(signals.get("list_commands", [])) >= 2 and overlays.get("default_columns_count", 0) == 0:
        opportunities.append(
            {
                "id": "table_output_columns",
                "title": "Curate table output with output.default_columns and column_formats",
                "evidence": signals["list_commands"][:5],
                "suggestion": "Configure output.default_columns, column_labels, and column_formats (currency, count) on list commands for cleaner human table output.",
            }
        )
    if (
        not is_recipe
        and manifest.get("has_skill_include")
        and not repo_scan.get("has_find_catalog_test")
    ):
        opportunities.append(
            {
                "id": "skill_include_catalog_test",
                "title": "Guard skill.include command references with runtime.FindCatalogCommand tests",
                "evidence": {"skill_include": True, "has_find_catalog_test": False},
                "suggestion": "Add a Go test calling runtime.FindCatalogCommand on command paths cited in skill.include so hand-written Skill guidance never drifts from the catalog.",
            }
        )
    if (
        not is_recipe
        and repo_scan.get("has_release_artifacts")
        and not manifest.get("has_update_github")
    ):
        opportunities.append(
            {
                "id": "github_self_update",
                "title": "Add update.github to cli.yaml for built-in self-updates",
                "evidence": {"has_release_artifacts": True, "has_update_github": False},
                "suggestion": "Configure update.github in cli.yaml so users can run <cli> update against signed GitHub Release archives.",
            }
        )
    return opportunities
