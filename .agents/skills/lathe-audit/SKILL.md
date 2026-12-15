---
name: lathe-audit
description: Audit a Lathe-generated CLI repository from a GitHub owner/repo, URL, or local checkout. Report a Baseline/Good/Strong rating, priority repairs, zero-config upgrade gains, and scenario-matched Lathe capability recommendations.
---

# Lathe Audit

This skill evaluates a downstream Lathe CLI repository against the current Lathe checkout. It separates contract defects from zero-configuration upgrade gains and scenario-matched features. The minimum rating for a valid Lathe repository is `Baseline`.

## Resolve the target

Accept a GitHub `owner/repo` slug, a GitHub URL, or a local directory path. If the user supplies a short project name, resolve the exact `owner/repo` with `gh` before you run the script. Make sure that the resolved repository contains a Lathe CLI module rather than only a backend service.

1. Run `gh search repos "<name>" --json fullName,description` when the user gives a short name.
2. Inspect candidate names for sibling CLI repositories such as `*-cli`, `*-connector`, or `*-skills`.
3. Pass `--subpath <dir>` only when you want to limit discovery to one subdirectory inside a monorepo.

## Run the audit script

Run the read-only collector from the Lathe repository root. The script clones remote repositories into a temporary scratch directory under `/Volumes/git/scratch` when that directory exists. It builds the target CLI inside scratch and runs isolated runtime probes with a temporary `HOME` and `XDG_CONFIG_HOME`. It deletes the scratch directory before it exits.

```bash
PYTHONDONTWRITEBYTECODE=1 uv run --no-project --with pyyaml python .agents/skills/lathe-audit/scripts/audit_repo.py <owner>/<repo> --format json
```

1. Pass `--static-only` only when the target repository cannot build on this host or when you forbid executing target code.
2. Pass `--format markdown` when you want a quick terminal summary instead of raw JSON.
3. If the script exits with code `2` and `no_lathe_module_found`, report that result and stop.

## Inspect recommendations

Read the complete JSON output before you write the report. Keep every claim tied to concrete evidence in `priority_repairs`, `zero_config_upgrades`, and `scenario_opportunities`. Never invent missing features or downgrade a simple CLI for omitting advanced features.

1. Make sure that each `priority_repairs` entry cites the exact command, file path, or probe failure from the JSON output.
2. Make sure that each `scenario_opportunities` entry names real commands or configuration files from the target repository.
3. If a target repository documents an intentional exception in its `README.md` or `AGENTS.md`, drop the conflicting suggestion.

## Present the report

Write the final report in the conversation language of the user. Map `Baseline`, `Good`, and `Strong` to `合格`, `良好`, and `优秀` in Chinese reports, and map `priority_repairs` to `优先修复`. Keep the rating floor at `Baseline` (`合格`) even when `priority_repairs` is nonempty.

1. Lead with the rating tier, the current Lathe version lag, and the schema lag (`target_schema_version` versus `baseline_schema_version`).
2. List `priority_repairs` in a dedicated block directly after the rating, or state `None` when the list is empty.
3. List `zero_config_upgrades` that the maintainer receives solely by bumping `github.com/lathe-cli/lathe` and running `lathe bootstrap`.
4. List `scenario_opportunities` with concrete command or overlay examples from the target repository.
5. End with a short maintainer message that highlights the highest-impact upgrade gains for their exact CLI.
