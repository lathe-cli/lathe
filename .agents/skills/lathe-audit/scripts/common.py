import json
import os
import re
import shutil
import subprocess
import tempfile
from pathlib import Path
from urllib.parse import urlsplit, urlunsplit

import yaml

FRAMEWORK_ROOT_COMMANDS = {
    "auth",
    "login",
    "commands",
    "completion",
    "help",
    "search",
    "skill",
    "snip",
    "update",
    "__lathe",
}

AGENT_ENV_MARKERS = (
    "AI_AGENT",
    "CLAUDECODE",
    "CODEX_SANDBOX",
    "CURSOR_AGENT",
    "ANTIGRAVITY_AGENT",
)

PRUNED_DIRS = {
    ".git",
    ".cache",
    "vendor",
    "node_modules",
    "dist",
    "bin",
    ".venv",
    "__pycache__",
}

PAGINATION_PARAM_NAMES = {
    "page",
    "pagesize",
    "page_size",
    "limit",
    "per_page",
    "perpage",
    "offset",
    "cursor",
    "page_token",
    "pagetoken",
}

CONTEXT_SCOPE_NAMES = {
    "project_id",
    "projectid",
    "project",
    "cluster",
    "cluster_name",
    "clustername",
    "cluster_id",
    "clusterid",
    "workspace",
    "workspace_id",
    "workspaceid",
    "namespace",
    "organization_id",
    "organizationid",
    "org_id",
    "orgid",
    "tenant_id",
    "tenantid",
}

STATUS_FIELD_NAMES = {"status", "state", "enabled", "archived", "active"}

SEMVER_RE = re.compile(
    r"^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$"
)

SET_JSON_LITERAL_RE = re.compile(
    r"--set\s+['\"]?([A-Za-z0-9_.\[\]-]+)=\s*['\"]?(\[[^\]]+\]|\{[^}]*\})"
)


def sanitize_url(raw):
    if not raw or not isinstance(raw, str):
        return raw
    if "://" not in raw:
        return raw
    parts = urlsplit(raw)
    netloc = parts.netloc
    if "@" in netloc:
        netloc = netloc.split("@", 1)[1]
    return urlunsplit((parts.scheme, netloc, parts.path, "", ""))


def parse_semver(version):
    if not version:
        return None
    match = SEMVER_RE.match(version.strip())
    if not match:
        return None
    major, minor, patch = int(match.group(1)), int(match.group(2)), int(match.group(3))
    pre = match.group(4) or ""
    if not pre:
        return (major, minor, patch, 1, ())
    tokens = []
    for part in pre.split("."):
        if part.isdigit():
            tokens.append((0, int(part)))
        else:
            tokens.append((1, part))
    return (major, minor, patch, 0, tuple(tokens))


def semver_lt(left, right):
    parsed_left = parse_semver(left)
    parsed_right = parse_semver(right)
    if parsed_left is None or parsed_right is None:
        return False
    return parsed_left < parsed_right


def run_cmd(cmd, cwd=None, env=None, timeout=60):
    try:
        proc = subprocess.run(
            cmd,
            cwd=cwd,
            env=env,
            capture_output=True,
            text=True,
            timeout=timeout,
            check=False,
        )
        return proc.returncode, proc.stdout, proc.stderr
    except subprocess.TimeoutExpired:
        return 124, "", "command timed out"
    except OSError as exc:
        return 127, "", str(exc)


def create_scratch_dir():
    base = Path("/Volumes/git/scratch")
    if base.is_dir():
        return Path(tempfile.mkdtemp(prefix="lathe-audit-", dir=str(base)))
    return Path(tempfile.mkdtemp(prefix="lathe-audit-"))


def load_yaml_file(path):
    try:
        data = yaml.safe_load(path.read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else {}
    except Exception:
        return {}


def read_lathe_baseline(lathe_repo):
    repo = Path(lathe_repo).resolve()
    spec_path = repo / "pkg" / "runtime" / "spec.go"
    catalog_path = repo / "pkg" / "runtime" / "catalog_schema.go"
    schema_version = None
    catalog_schema_version = None
    if spec_path.is_file():
        match = re.search(
            r"const\s+SchemaVersion\s*=\s*(\d+)", spec_path.read_text(encoding="utf-8")
        )
        if match:
            schema_version = int(match.group(1))
    if catalog_path.is_file():
        match = re.search(
            r"const\s+CatalogSchemaVersion\s*=\s*(\d+)",
            catalog_path.read_text(encoding="utf-8"),
        )
        if match:
            catalog_schema_version = int(match.group(1))
    code, out, _ = run_cmd(
        ["git", "-C", str(repo), "tag", "--list", "v*", "--sort=-v:refname"],
        timeout=15,
    )
    tags = [line.strip() for line in out.splitlines() if line.strip()] if code == 0 else []
    tags.sort(key=lambda t: parse_semver(t) or (0, 0, 0, -1, ()), reverse=True)
    latest_tag = tags[0] if tags else ""
    latest_stable = ""
    for tag in tags:
        parsed = parse_semver(tag)
        if parsed and parsed[3] == 1:
            latest_stable = tag
            break
    code, sha_out, _ = run_cmd(
        ["git", "-C", str(repo), "rev-parse", "--short", "HEAD"], timeout=15
    )
    head_short = sha_out.strip() if code == 0 else ""
    capabilities_path = (
        Path(__file__).resolve().parent.parent / "references" / "capabilities.json"
    )
    capabilities = json.loads(capabilities_path.read_text(encoding="utf-8"))
    return {
        "lathe_repo": str(repo),
        "head": head_short,
        "latest_tag": latest_tag,
        "latest_stable_tag": latest_stable,
        "schema_version": schema_version,
        "catalog_schema_version": catalog_schema_version,
        "capabilities": capabilities,
    }


def parse_github_target(target):
    stripped = target.strip().rstrip("/")
    url_match = re.match(
        r"^https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?(?:/tree/([^/]+)(?:/(.+))?)?$",
        stripped,
    )
    if url_match:
        return {
            "owner_repo": f"{url_match.group(1)}/{url_match.group(2)}",
            "ref": url_match.group(3) or "",
            "subpath": url_match.group(4) or "",
        }
    slug_match = re.match(r"^([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)$", stripped)
    if slug_match:
        return {
            "owner_repo": f"{slug_match.group(1)}/{slug_match.group(2)}",
            "ref": "",
            "subpath": "",
        }
    return None


def acquire_target(target, subpath, scratch_dir):
    candidate = Path(target)
    if candidate.is_dir():
        resolved = candidate.resolve()
        code, out, _ = run_cmd(
            ["git", "-C", str(resolved), "rev-parse", "HEAD"], timeout=15
        )
        return {
            "input": target,
            "is_local": True,
            "repo_dir": resolved,
            "owner_repo": "",
            "head_sha": out.strip() if code == 0 else "",
            "subpath": subpath,
        }
    parsed = parse_github_target(target)
    if not parsed:
        raise RuntimeError(
            f"Unsupported target {target!r}. Provide <owner>/<repo>, a GitHub URL, or a local directory."
        )
    owner_repo = parsed["owner_repo"]
    ref = parsed["ref"]
    effective_subpath = subpath or parsed["subpath"]
    dest = scratch_dir / "repo"
    clone_args = ["gh", "repo", "clone", owner_repo, str(dest), "--", "--depth=1"]
    if ref:
        clone_args.extend(["--branch", ref])
    code, _, err = run_cmd(clone_args, timeout=120)
    if code != 0:
        if dest.exists():
            shutil.rmtree(dest, ignore_errors=True)
        git_cmd = [
            "git",
            "clone",
            "--depth",
            "1",
            f"https://github.com/{owner_repo}.git",
            str(dest),
        ]
        if ref:
            git_cmd.extend(["--branch", ref])
        code2, _, err2 = run_cmd(git_cmd, timeout=120)
        if code2 != 0:
            raise RuntimeError(
                f"Failed to clone {owner_repo}: {err.strip() or err2.strip()}"
            )
    sha_code, sha_out, _ = run_cmd(
        ["git", "-C", str(dest), "rev-parse", "HEAD"], timeout=15
    )
    return {
        "input": target,
        "is_local": False,
        "repo_dir": dest,
        "owner_repo": owner_repo,
        "head_sha": sha_out.strip() if sha_code == 0 else "",
        "subpath": effective_subpath,
    }


def discover_lathe_modules(repo_dir, subpath=""):
    repo_root = repo_dir.resolve()
    search_root = (repo_root / subpath).resolve() if subpath else repo_root
    if not search_root.is_relative_to(repo_root):
        raise ValueError(f"Subpath {subpath!r} escapes repository root")
    if not search_root.is_dir():
        return []
    go_modules = []
    for root, dirs, files in os.walk(search_root):
        dirs[:] = sorted(d for d in dirs if d not in PRUNED_DIRS)
        if "go.mod" in files:
            gomod_path = Path(root) / "go.mod"
            try:
                content = gomod_path.read_text(encoding="utf-8", errors="ignore")
            except OSError:
                continue
            if "github.com/lathe-cli/lathe" in content:
                go_modules.append({"dir": Path(root), "kind": "go_module"})
    recipes = []
    for root, dirs, files in os.walk(search_root):
        dirs[:] = sorted(d for d in dirs if d not in PRUNED_DIRS)
        current = Path(root)
        if any(current == m["dir"] or m["dir"] in current.parents for m in go_modules):
            continue
        if "cli.yaml" in files and (current / "specs" / "sources.yaml").is_file():
            recipes.append({"dir": current, "kind": "recipe"})
    return go_modules + recipes
