import re
from collections import Counter, defaultdict

from common import CONTEXT_SCOPE_NAMES, STATUS_FIELD_NAMES


def analyze_catalog_signals(catalog_commands, generated, sources, overlays):
    signals = {
        "has_pagination": False,
        "has_page_pagination": bool(overlays.get("page_param_commands")),
        "page_pagination_examples": list(overlays.get("page_param_commands", []))[:5],
        "scope_flag_counts": {},
        "typed_body_candidates": [],
        "resolve_candidates": [],
        "shortcut_body_candidates": [],
        "list_commands": [],
        "group_counts": {},
        "max_groups_in_service": 0,
        "dotted_groups": [],
        "max_commands_in_group": 0,
        "has_nested_groups": False,
        "total_visible_commands": 0,
    }
    graphql_services = set()
    for src in sources.get("sources", []):
        if src.get("backend") == "graphql":
            graphql_services.add(src["id"])
            if src.get("display_name"):
                graphql_services.add(src["display_name"])
    scope_counter = Counter()
    group_counter = Counter()
    service_groups = defaultdict(set)
    groups_map = defaultdict(list)
    body_flag_set = set(overlays.get("body_flags_commands", []))
    for cmd in catalog_commands:
        if not isinstance(cmd, dict):
            continue
        path = cmd.get("path") if isinstance(cmd.get("path"), list) else []
        cmd_path = " ".join(str(p) for p in path)
        if not cmd.get("hidden"):
            signals["total_visible_commands"] += 1
        service = str(cmd.get("service", ""))
        group = str(cmd.get("group", ""))
        use = str(cmd.get("use", ""))
        if "/" in group:
            signals["has_nested_groups"] = True
        if "." in group:
            signals["dotted_groups"].append(group)
        group_key = f"{service}:{group}" if service else group
        group_counter[group_key] += 1
        service_groups[service or "default"].add(group)
        groups_map[group_key].append(cmd)
        http = cmd.get("http") if isinstance(cmd.get("http"), dict) else {}
        method = str(http.get("method", "")).upper()
        path_tpl = str(http.get("path_template", ""))
        flags = cmd.get("flags") if isinstance(cmd.get("flags"), list) else []
        output = cmd.get("output") if isinstance(cmd.get("output"), dict) else {}
        body = cmd.get("body") if isinstance(cmd.get("body"), dict) else None
        is_graphql = (
            service in graphql_services
            or path_tpl == "/graphql"
            or bool(body and body.get("merge_path"))
        )
        mutation = str(cmd.get("mutation", ""))
        if output.get("pagination"):
            signals["has_pagination"] = True
        flag_names = set()
        has_body_flags = False
        has_resolve = False
        for fl in flags:
            if not isinstance(fl, dict):
                continue
            fname = str(fl.get("name", "") or fl.get("flag", ""))
            f_low = fname.lower().replace("-", "_")
            flag_names.add(f_low)
            if fl.get("location") == "body":
                has_body_flags = True
            if fl.get("resolve"):
                has_resolve = True
            if f_low in CONTEXT_SCOPE_NAMES:
                scope_counter[f_low] += 1
        if "page" in flag_names and (
            "pagesize" in flag_names
            or "page_size" in flag_names
            or "limit" in flag_names
            or "per_page" in flag_names
            or output.get("pagination")
        ):
            signals["has_pagination"] = True
            signals["has_page_pagination"] = True
            if len(signals["page_pagination_examples"]) < 5:
                signals["page_pagination_examples"].append(cmd_path)
        if (
            not cmd.get("hidden")
            and method == "GET"
            and (use == "list" or use.startswith("list-") or output.get("list_path"))
        ):
            signals["list_commands"].append(cmd_path)
        if (
            not cmd.get("hidden")
            and not is_graphql
            and method in ("POST", "PUT", "PATCH")
            and body
            and "json" in str(body.get("media_type", "")).lower()
            and not has_body_flags
            and f"{service}:{use}" not in body_flag_set
        ):
            schema = body.get("schema") if isinstance(body.get("schema"), dict) else {}
            props = schema.get("properties") if isinstance(schema.get("properties"), dict) else {}
            if props:
                scalar_props = [
                    k
                    for k, v in props.items()
                    if isinstance(v, dict)
                    and v.get("type") in ("string", "integer", "number", "boolean", "array")
                ]
                if scalar_props and len(props) <= 12:
                    signals["typed_body_candidates"].append(
                        {"command": cmd_path, "method": method, "properties": scalar_props[:6]}
                    )
                if mutation != "read":
                    for field_name in props:
                        if field_name.lower() in STATUS_FIELD_NAMES:
                            signals["shortcut_body_candidates"].append(
                                {"command": cmd_path, "field": field_name}
                            )
                            break
        if (
            not cmd.get("hidden")
            and not is_graphql
            and mutation != "read"
            and method in ("POST", "PUT", "PATCH")
            and re.search(r"(^|-)(set-status|update-status|toggle)($|-)", use)
            and not any(c["command"] == cmd_path for c in signals["shortcut_body_candidates"])
        ):
            signals["shortcut_body_candidates"].append({"command": cmd_path, "field": "status"})
        if has_resolve:
            overlays["resolve_count"] = max(overlays.get("resolve_count", 0), 1)
    if not signals["typed_body_candidates"] and generated.get("static_flat_body_candidates"):
        for item in generated["static_flat_body_candidates"]:
            if item["service"] in graphql_services:
                continue
            if not any(f"{item['service']}:" in b for b in body_flag_set):
                signals["typed_body_candidates"].append(
                    {
                        "command": f"{item['service']} {item['operation_id']} ({item['method']} {item['path']})",
                        "method": item["method"],
                        "properties": item["properties"],
                    }
                )
    for group_key, cmds in sorted(groups_map.items()):
        list_cmd = None
        for cmd in cmds:
            if cmd.get("hidden"):
                continue
            http = cmd.get("http") if isinstance(cmd.get("http"), dict) else {}
            method = str(http.get("method", "")).upper()
            use = str(cmd.get("use", ""))
            flags = cmd.get("flags") if isinstance(cmd.get("flags"), list) else []
            output = cmd.get("output") if isinstance(cmd.get("output"), dict) else {}
            path_str = " ".join(str(p) for p in cmd.get("path", []))
            has_unfilled_required = any(
                isinstance(f, dict) and f.get("required") and not f.get("default")
                for f in flags
            )
            if (
                method == "GET"
                and not has_unfilled_required
                and not output.get("pagination")
                and (use == "list" or use.startswith("list-"))
            ):
                list_cmd = path_str
                break
        if not list_cmd:
            continue
        id_targets = []
        for cmd in cmds:
            if cmd.get("hidden"):
                continue
            path_str = " ".join(str(p) for p in cmd.get("path", []))
            if path_str == list_cmd:
                continue
            flags = cmd.get("flags") if isinstance(cmd.get("flags"), list) else []
            for f in flags:
                if not isinstance(f, dict):
                    continue
                fname = str(f.get("name", ""))
                loc = str(f.get("location", ""))
                if (
                    loc == "path"
                    and f.get("type", "string") == "string"
                    and not f.get("resolve")
                    and (fname.lower() == "id" or fname.lower().endswith("_id") or fname.lower().endswith("id"))
                ):
                    id_targets.append({"command": path_str, "param": fname})
                    break
        if id_targets:
            signals["resolve_candidates"].append(
                {
                    "group": group_key,
                    "lookup_command": list_cmd,
                    "target_commands": [t["command"] for t in id_targets[:4]],
                    "param": id_targets[0]["param"],
                }
            )
    signals["scope_flag_counts"] = {
        k: v for k, v in scope_counter.most_common() if v >= 4
    }
    signals["group_counts"] = dict(group_counter)
    signals["max_groups_in_service"] = (
        max(len(g) for g in service_groups.values()) if service_groups else 0
    )
    signals["dotted_groups"] = sorted(set(signals["dotted_groups"]))
    signals["max_commands_in_group"] = max(group_counter.values()) if group_counter else 0
    return signals
