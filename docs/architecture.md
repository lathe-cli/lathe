# Architecture

This document owns Lathe's system boundaries, package responsibilities, and
invariants. Configuration and command usage belong in [CLI usage](cli-usage.md);
serialized compatibility belongs in [Machine contracts](contracts.md).

## System Model

Lathe has a codegen phase and a runtime phase. The generated Go packages are the
compile-time seam between them.

```mermaid
flowchart LR
    subgraph codegen["Codegen time"]
        Sources["specs/sources.yaml"]
        Policy["cli.yaml + overlays + Skill includes"]
        Sync["specsync"]
        Parse["backend parsers"]
        Normalize["raw IR -> runtime specs"]
        App["internal codegen app"]
        Generate["generated Go + Agent Skill"]

        Sources --> Sync --> Parse --> Normalize --> App --> Generate
        Policy --> App
    end

    subgraph runtime["Generated CLI runtime"]
        Build["go build"]
        Mount["generated.Mount"]
        CLI["Cobra command tree + catalog"]
        Invoke["runtime.InvokeOperation"]
        API["HTTP API"]

        Build --> Mount --> CLI --> Invoke --> API
    end

    Generate --> Build
```

Codegen reads API specs and project configuration. Runtime executes only
compiled declarations; it never reads raw specs, overlays, or sync cache state.

## Codegen Pipeline

1. `internal/sourceconfig` loads `specs/sources.yaml`.
2. `internal/specsync` checks out immutable Git inputs or stages an explicit
   `local_path`, then records `sync-state.yaml`.
3. One backend under `internal/codegen/backends/` parses Swagger 2.0, OpenAPI 3,
   protobuf with `google.api.http`, or policy-curated GraphQL into
   `rawir.RawModule`.
4. `internal/codegen/normalize` projects backend facts into
   `[]runtime.CommandSpec`.
5. `internal/overlay` applies supported codegen-time overrides.
6. `internal/lathecmd` collects modules, workflows, and optional Skill output in
   `internal/codegen/app.App`, validates the composition, then renders owned
   outputs.

The main generated outputs are:

```text
internal/generated/<module>/<module>_gen.go
internal/generated/workflows/workflows_gen.go   # when workflows exist
internal/generated/modules_gen.go
internal/generated/skillbundle/                 # when skill.bundle is enabled
<skill.root>/<cli-name>/                         # when Skill generation is enabled
```

`<module>_gen.go` contains compiled API operation specs. `workflows_gen.go`
contains compiled workflow specs. `modules_gen.go` exposes `generated.Mount`,
which attaches compiled source provenance, then mounts API modules,
workflows, then bundled capabilities in a stable order.
`generated.MountModules` remains a compatibility alias.

## Package Ownership

| Package | Phase | Responsibility |
|---|---|---|
| `cmd/lathe` | codegen | Generator executable entrypoint for `init`, `skill`, `specsync`, `codegen`, `bootstrap`, `verify`, and `version`. |
| `internal/lathecmd` | codegen | Command routing and orchestration; resolves flags, builds the generated app, and owns workflow normalization. |
| `internal/searchcheck` | verification | Runs queries against built CLIs and checks expected ranks and changes between builds. |
| `internal/sourceconfig` | codegen | Validates Git and local spec source declarations. |
| `internal/specsync` | codegen | Stages source files and validates sync state. |
| `internal/codegen/backends/*` | codegen | Converts one supported spec format into raw IR. |
| `internal/codegen/rawir` | codegen | Backend-neutral facts needed before runtime normalization. |
| `internal/codegen/normalize` | codegen | Produces deterministic runtime operation specs. |
| `internal/overlay` | codegen | Parses supported command, group, parameter, context, body, and output overrides. |
| `internal/codegen/app` | codegen | Collects and validates modules, workflows, and Skill capabilities before writing output. |
| `internal/codegen/render` | codegen | Renders generated Go and Agent Skill files. |
| `internal/projectinit` | codegen | Implements the `lathe init` starter contract and Git postconditions. |
| `internal/latheskill` | distribution | Embeds Lathe's own Agent Skill. |
| `pkg/config` | runtime | Loads the embedded manifest and persists per-host credentials, active contexts, and saved command snips. |
| `pkg/runtime` | runtime | Builds operation/workflow commands, catalog data, requests, auth, body handling, pagination, streaming, polling, output, and stable errors. |
| `internal/auth` | runtime | Implements `auth login`, `logout`, `status`, and context commands. |
| `pkg/lathe` | runtime | Provides the generated-CLI entrypoint, framework commands, version/update support, and `__lathe verify`. |
| `pkg/skillbundle` | runtime | Mounts the bundled Skill install command for CLIs generated with `skill.bundle: true`. |

`internal/**` is implementation-only. `pkg/**` is linked by downstream generated
CLIs and is therefore a compatibility-sensitive surface.

## Runtime Request Path

Downstream applications can wrap the generated mount with `lathe.WithCommands`.
The wrapper calls `runtime.RegisterCustom` after the generated modules load.
A bare Cobra `AddCommand` supplies no catalog metadata. Registration binds the
leaf and its catalog entry together so discovery and execution use the same tree.
Catalog schema 33 adds custom leaves. Generated schema 26 stays compatible.

An operation override replaces only the Cobra leaf. Workflow steps and runtime
schema requests keep their compiled operations. They cannot call a downstream
Cobra handler through an operation ID.

Generated API commands and workflow steps share `runtime.InvokeOperation`.

```mermaid
sequenceDiagram
    participant Command as "Cobra command or workflow step"
    participant Context as "active context resolver"
    participant Host as "host and auth loader"
    participant Body as "request builder"
    participant Schema as "optional runtime schema preflight"
    participant Client as "HTTP runtime"
    participant Output as "formatter"

    Command->>Context: resolve explicit flag, env, stored context
    Command->>Host: select hostname and credentials
    Command->>Body: build path, query, headers, form, and body
    Command->>Schema: validate compiled JSON body structure
    opt body.runtime_schema
        Command->>Schema: fetch and validate JSON Schema
    end
    Command->>Client: invoke operation
    Client->>Output: return or stream result
```

An operation `dry_run.mode=http_preview` resolves the request without network
access and skips runtime-schema fetching. The preview flag is `dry_run.flag`
from `commands show` (usually `--dry-run`). Normal execution can paginate, poll long-running operations, collect
configured streams, and persist a declared active context only after a
successful completed operation.

## Cloudflare Access Boundary

Cloudflare Access is an optional per-host layer alongside API authentication.
`hosts.yml` stores the `cloudflare_access` switch. `cli.yaml` does not declare it.
Access setup requires at least one catalog command with `auth.required=true`.
Agents inspect `commands --include-hidden --json` before any Access setup commands.
If no command requires authentication, agents stop without attempting Access setup.
For supported CLIs, users install `cloudflared` and complete Access login before CLI authentication.

API execution, credential validation, OAuth device requests, and refresh share
`runtime.HostClientOptions(ctx, hostname, entry, insecure)`. Each path constructs
client options separately, so these paths need one shared constructor.
`runtime.WithAccessSession` gives them one session per CLI invocation.
The HTTP layer obtains a token on the first real request for an enabled origin.
It reuses that token for the same origin during the invocation.

One redirect policy applies the redirect limit, Access origin checks,
operation-specific callbacks, and the standard header allowlist.
The Access transport checks the origin and token expiry before every attempt
and adds the token only for the enabled HTTPS origin.

The shared lookup uses `context.WithoutCancel(firstCtx)` with its own 8-second timeout.
Its goroutine can complete and cache the result after one caller cancels.
Each caller waits on its own context and the shared completion signal.
Canceling one caller stops only that caller's wait, not the shared lookup.

For Access, the runtime executes only
`cloudflared access token -app=<HTTPS origin>`.
It uses fixed arguments without a shell. It adds the token as `Cf-Access-Token` alongside the API credential.
Lathe does not persist Access tokens or read or write the `cloudflared` cache.
`cloudflared` owns its cache. Lathe does not initiate Access browser login or
replay a request after an Access authentication failure.

The origin is the HTTPS scheme, hostname, and effective port. Subdomains and
other ports do not receive the token. Enabled requests reject redirects to
another origin and reject insecure TLS. A 302 to `*.cloudflareaccess.com` only
supplies an error hint. It cannot enable Access or trigger a subprocess.
Disabled hosts never invoke `cloudflared`. Status, help, verification, and HTTP
previews do not obtain tokens. The updater uses its own HTTP path.

The strongest simpler alternative is a downstream `RunOptions` or transport hook.
The existing transport hook does not cover authentication and refresh.
A downstream implementation duplicates origin, redirect, and credential-safety
responsibilities across those paths. The shared constructor keeps that policy
in the runtime without changing generated operation declarations.

One origin must use one Access application. Different application audiences by
path are unsupported. Expired Access login requires user action before another run.
Existing credentials for a proxy host remain separate and unchanged.

## Capability Composition

Lathe composes first-party capabilities at generation time; it does not load
runtime plugins.

- `skill.bundle: true` embeds the generated Skill and mounts
  `<cli> skill install` through `pkg/skillbundle`, so Lathe's `go.mod` selects
  the Kitup dependency versions.
- `workflow.commands` renders workflow specs and mounts them as normal root
  commands.
- `catalog.cli.capabilities` records compiled capabilities such as
  `skill.bundle` and `workflow.dsl`.
- `__lathe verify --json` adds capability-specific checks when those features
  are present.

There is no public generated-app ABI, remote extension loader, or third-party
codegen hook. External Go code can still be linked by a downstream application,
but it is outside Lathe's generated capability contract.

## Invariants

1. `pkg/runtime` does not import `internal/codegen/**`.
2. Git sources require an immutable `pinned_tag`; `local_path` sources
   intentionally follow the referenced working tree. The two modes cannot be
   mixed within one source entry, but one manifest may contain entries of both
   kinds.
3. `sync-state.yaml` must match the declared source mode, pinned ref, or resolved
   local path before codegen proceeds.
4. Backends converge on one raw IR and one runtime operation model. Backend
   details do not branch the runtime.
5. Overlays are merged at codegen time. Runtime packages do not know overlay
   syntax or file locations.
6. Generated output is static Go and Skill data. Building or running a generated
   CLI does not invoke codegen or require spec tooling.
7. Host selection is per invocation. An operator may mark one host in
   `hosts.yml` as selected; the mark is overridable per invocation and the
   resolved host is always reportable with its source. Active account contexts
   are stored under a selected host.
8. API commands, workflow steps, catalog entries, generated Skills, and verify
   checks must describe the same compiled command surface.
9. Generated files are outputs. Change specs, `cli.yaml`, or overlays, then
   regenerate instead of editing generated code.

## Related Contracts

- [CLI usage](cli-usage.md)
- [Machine contracts](contracts.md)
- [Workflow commands](workflow.md)
- [Application initializer](lathe-init-design.md)

## OAuth PKCE

`internal/auth` owns the login commands. `internal/oauthflow` owns OIDC discovery,
PKCE exchange, loopback callbacks, and identity validation. `pkg/runtime` uses
that protocol module for refresh. These paths share the saved host credentials
and refresh lock. They do not share API authentication headers with the issuer.

PKCE credentials retain the resolved issuer and client ID. Refresh follows the
saved login type and issuer instead of current manifest defaults. OIDC subject
and nonce bind optional refresh identity results to the original login.
The device flow retains its service-specific JSON endpoints.

An embedded helper was the closest alternative. It still requires each consumer
to implement commands, credential storage, and refresh. The built-in flow owns
that repeated work while application-specific session consumers remain downstream.
