# envctl

A lightweight CLI tool that enables developers to use a secrets manager as the single source of truth for application secrets during local development.

## Table of Contents

- [Supported Backends](#supported-backends)
- [Features](#features)
- [Installation](#installation)
  - [Install Script](#install-script)
  - [From Source](#from-source)
  - [Build Locally](#build-locally)
  - [Updating](#updating)
  - [Shell Completions](#shell-completions)
- [Quick Start](#quick-start)
- [Usage](#usage)
  - [Direct Execution](#direct-execution-preferred)
  - [Docker Compose Workflow](#docker-compose-workflow)
  - [Shell Integration](#shell-integration)
  - [Inspect Secrets](#inspect-secrets)
- [Configuration](#configuration)
  - [Basic Configuration](#basic-configuration)
  - [Advanced Configuration](#advanced-configuration)
  - [Multi-Application Configuration](#multi-application-configuration)
  - [Mappings-Only Mode](#mappings-only-mode-default)
  - [Configuration Precedence](#configuration-precedence)
  - [AWS Secret Format](#aws-secret-format)
  - [Secret Reference Syntax](#secret-reference-syntax)
  - [File Sinks](#file-sinks)
  - [Cache Configuration](#cache-configuration)
- [Caching](#caching)
  - [How It Works](#how-it-works)
  - [Security](#security)
  - [Cache Control](#cache-control)
- [AWS Setup](#aws-setup)
  - [Authentication](#authentication)
  - [Required IAM Permissions](#required-iam-permissions)
  - [Creating Secrets in AWS](#creating-secrets-in-aws)
- [1Password Setup](#1password-setup)
  - [Prerequisites](#prerequisites)
  - [Configuration](#configuration-1)
  - [Field Mapping](#how-1password-items-map-to-environment-variables)
  - [Creating Items](#creating-items-for-envctl)
  - [Authentication](#authentication-1)
- [Using envctl as a Go Library](#using-envctl-as-a-go-library)
- [CLI Reference](#cli-reference)
  - [Global Flags](#global-flags)
  - [Commands](#commands)
- [Examples](#examples)
- [Security](#security-1)
- [Troubleshooting](#troubleshooting)
- [License](#license)

## Supported Backends

| Backend | Authentication | Best For |
|---------|---------------|----------|
| **AWS Secrets Manager** | IAM credentials, SSO, profiles | Teams using AWS infrastructure |
| **1Password** | Biometrics (Touch ID, Windows Hello), CLI | Teams using 1Password for secrets |

## Features

- **Single source of truth** - Use the same secrets in local development that run in production
- **Multiple backends** - Support for AWS Secrets Manager and 1Password
- **Minimal secrets on disk** - Inject secrets directly into process environment; generate `.env` files only when needed
- **Simple developer experience** - `envctl run -- make dev` is all you need
- **Self-documenting** - Config files declare what secrets an app needs without containing values
- **Biometric authentication** - 1Password backend supports Touch ID, Windows Hello, and other biometrics
- **Docker Compose compatible** - Full support for `.env` file workflows
- **Intelligent caching** - Secure local caching reduces API calls and improves performance (AWS backend)
- **Interactive secret editor** - Browse and edit secrets with a TUI (`envctl edit`)
- **Self-updating** - Update to the latest version with `envctl self update`

## Installation

### Install Script

```bash
curl -fsSL https://raw.githubusercontent.com/sentiolabs/envctl/main/scripts/install.sh | bash
```

This detects your platform (macOS/Linux, amd64/arm64), verifies the release archive
against `checksums.txt`, and installs the latest stable release to writable
`/usr/local/bin` or otherwise `~/.local/bin`. It needs curl or wget, tar, and
sha256sum or shasum. Re-running it reinstalls the selected release.

Use `bash -s -- --tag=v1.2.3` to select a release. The existing script URL,
`--force`, `--tag TAG`, `--tag=TAG`, and `TAG`/`FORCE` environment variables
remain compatible with older envctl updaters; `--force` is now redundant.

### From Source

Building from source requires Go **1.27.1** or newer.

```bash
go install github.com/sentiolabs/envctl/cmd/envctl@latest
```

### Build Locally

```bash
git clone https://github.com/sentiolabs/envctl.git
cd envctl
mise install
mise exec -- task build
# Binary is at ./bin/envctl
```

Tool versions live in `mise.toml`. With mise activated, run `task ci` for the
local verification suite and `task release-snapshot` to build all release archives.
Existing `make` targets still forward to Task, including version metadata
overrides and `make install` to `GOBIN` or `GOPATH/bin`.

### Updating

```bash
envctl self update           # update to the newest release on your channel
envctl self update --check   # show what would be installed
envctl self update -y        # skip the confirmation prompt
```

Updates use selfupdate-go v0.2.0's native `ArchiveInstaller`: download the
platform archive, verify SHA-256, and atomically replace the running executable
at its resolved path. Updates do not invoke the install script, bash, or curl.
On macOS, the installer attempts ad-hoc code signing and reports signing failures
as warnings. Package-managed locations (including Homebrew and Nix) are refused
with upgrade guidance; unwritable destinations return an error instead of
installing another copy elsewhere.

`--check` downloads no release archives and does not replace the binary. Every
update invocation, including `--check`, may remove a stale `<binary>.new` left
by an interrupted update. Checksums detect corruption against the release's
published manifest; they are not publisher signatures.

#### Release channels

`self update` follows one of three channels:

| Channel | Serves | Tag shape |
|---|---|---|
| `stable` | Official releases (default) | `v1.3.0` |
| `rc` | Release candidates | `v1.4.0-rc.1` |
| `nightly` | Daily builds from `main` | `v1.3.1-nightly.20260904` |

```bash
envctl self channel          # show the current channel
envctl self channel rc       # switch (asks for confirmation)
envctl self channel rc -y    # switch without prompting
envctl self channel stable   # back to releases
envctl self update --force   # allow downgrade when returning from a newer prerelease
```

A newer stable release always wins. On the `rc` channel you are offered `v1.4.0` the moment it ships, even if `v1.4.0-rc.3` is what you have.

The channel is stored in `$XDG_CONFIG_HOME/envctl/config.yaml` (default `~/.config/envctl/config.yaml`), separate from the project's `.envctl.yaml`, so a team never inherits one developer's opt-in.

### Shell Completions

Enable tab completion for commands, flags, and environment names:

**Bash:**
```bash
# Linux
envctl completion bash > /etc/bash_completion.d/envctl

# macOS with Homebrew
envctl completion bash > $(brew --prefix)/etc/bash_completion.d/envctl

# Load in current session only
source <(envctl completion bash)
```

**Zsh:**
```bash
# Add to fpath (persistent)
envctl completion zsh > "${fpath[1]}/_envctl"

# Or for Oh My Zsh
envctl completion zsh > ~/.oh-my-zsh/completions/_envctl

# Load in current session only
source <(envctl completion zsh)
```

After installing completions, restart your shell or source your profile.

### Cutting a release candidate

Release candidates are manual tags on `main` using the next version and a dotted counter. The dot matters: semver compares `rc.10` and `rc.9` numerically but `rc10` and `rc9` lexically.

```bash
git tag -a v0.9.0-rc.1 -m "v0.9.0-rc.1"
git push origin v0.9.0-rc.1
```

Stable and prerelease workflows verify the exact release commit with the same
lint and Linux/macOS build, vet, and test jobs used by CI before publishing
archives. Manual `Pre-release` runs must select an rc, alpha, beta, or nightly tag.
Alpha/beta releases remain publishable but are not additional update channels.

At 06:00 UTC, the nightly workflow tags `v<next patch>-nightly.YYYYMMDD` when
`main` has new commits. Same-day reruns skip complete releases or retry an
incomplete release at its original tag commit; existing tags are never moved.
Nightly releases and their tags expire after seven days.

## Quick Start

### 1. Initialize Configuration

**For AWS Secrets Manager:**
```bash
cd your-project
envctl init --secret myapp/dev
```

**For 1Password:**
```bash
cd your-project
envctl init --backend 1password --secret "My App Secrets"
```

This creates `.envctl.yaml`:

<details>
<summary>AWS Secrets Manager config</summary>

```yaml
version: 1
default_environment: dev

environments:
  dev:
    secret: myapp/dev
```
</details>

<details>
<summary>1Password config</summary>

```yaml
version: 1

1pass:
  vault: Development
  account: my-team

default_environment: dev

environments:
  dev:
    secret: My App Dev Secrets
```
</details>

### 2. Validate Setup

```bash
envctl validate
```

Output:
```
✓ Config file: .envctl.yaml
✓ Environment: dev
✓ Mode: mappings-only (explicit keys only)
✓ Backend: aws (authenticated)
✓ Secret 'myapp/dev': accessible (5 keys)

Total: 5 environment variables will be set
```

### 3. Run Your Application

```bash
# Secrets injected directly into process memory
envctl run -- go run ./cmd/server
envctl run -- npm start
envctl run -- python app.py
```

## Usage

### Direct Execution (Preferred)

Secrets are injected into the process environment and never touch disk:

```bash
# Use default environment from config
envctl run -- go run ./cmd/server

# Specify environment
envctl run -e staging -- npm start

# Override specific values
envctl run --set DEBUG=true --set LOG_LEVEL=debug -- make dev

# Verbose mode for debugging
envctl run -v -- ./app
```

### Docker Compose Workflow

**Preferred: Direct injection (no files on disk)**

Define environment variables without values in your compose file:

```yaml
services:
  api:
    build: .
    environment:
      - DATABASE_URL
      - API_KEY
      - REDIS_URL
```

Then run with envctl:

```bash
envctl run -- docker compose up
```

Docker inherits the variables from envctl's environment - secrets never touch disk.

#### Bind-mounting file sinks

Export the run directory with `files_dir_as` and mount it read-only:

```yaml
# docker-compose.yml
services:
  api:
    volumes:
      - ${ASGARD_SAML_DIR:-./certs}:/secrets/saml:ro
    environment:
      APP_SAML_KEY_FILE: /secrets/saml/sp.key
```

```bash
envctl run -a asgard-api -e local-saml -- docker compose up -d --wait
```

Two things to know about detached compose:

1. `docker compose up -d` returns before the container has booted. envctl
   removes the run directory the moment compose exits, so a container that
   reads its files at startup can find an empty mount. Pass `--wait` (or gate
   the dependency on a healthcheck) so the reads finish before envctl
   returns.
2. The containers outlive `envctl run`. When one restarts later (a laptop
   reboot with `restart: unless-stopped`, for instance) the directory is
   gone. Apps that read their files once at boot keep working until then.
   The fix is to re-run the envctl command.

On macOS `$TMPDIR` resolves under `/private/var/folders`, which Docker
Desktop shares by default, so the bind mount works without extra sharing.

**Alternative: Generate .env file**

When direct injection isn't possible (e.g., detached mode, CI pipelines):

```bash
# Generate .env and start containers
envctl env > .env
docker compose up -d

# Or as a one-liner
envctl env > .env && docker compose up -d

# Write directly to file
envctl env -o .env
```

> **Important**: Add `.env` to your `.gitignore` - it's a generated artifact, not source of truth.

### Shell Integration

For direnv or shell eval:

```bash
# Export for current shell
eval "$(envctl export)"

# Different formats
envctl export --format shell  # export KEY="VALUE"
envctl export --format env    # KEY=VALUE
envctl export --format json   # {"KEY": "VALUE"}
```

### Several Applications in One Run

`--apps` exports several applications as one JSON object keyed by
application name. It needs `--format json` and a config with
`applications:`. A secret that more than one application includes is read
from the backend once per run, so a 1Password config authorizes once
instead of once per application:

```bash
envctl export --apps api,worker,web --env local --format json
# {"api": {"KEY": "VALUE"}, "web": {...}, "worker": {...}}
```

Each application keeps its own values, so a key that two applications
resolve differently stays correct in each. The run fails as a whole if any
application fails, and prints nothing. A tool that starts several services
(a Tilt or Skaffold dev loop, a test harness) can call this once and hand
each service its own object.

### Inspect Secrets

```bash
# List all keys (not values) and their sources
envctl list
# Output:
# DATABASE_URL    (from: myapp/dev)
# REDIS_URL       (from: myapp/dev)
# DD_API_KEY      (from: shared/datadog)

# Quiet mode - just key names
envctl list --quiet

# Get a single value (for scripts)
envctl get DATABASE_URL
psql "$(envctl get DATABASE_URL)"

# Get from specific secret (bypass config)
envctl get --secret myapp/prod#API_KEY
```

## Configuration

### Basic Configuration

Create `.envctl.yaml` in your project root:

```yaml
version: 1
default_environment: dev

environments:
  dev:
    secret: myapp/dev       # Single-source shorthand
  staging:
    - secret: myapp/staging # List format (for multiple sources)
  prod:
    - secret: myapp/prod
```

### Advanced Configuration

Environments are ordered lists of secret sources. The first source is the primary; additional sources provide supplementary keys.

```yaml
version: 1
default_environment: dev

aws:
  region: us-east-1
  profile: mycompany-dev

environments:
  dev:
    - secret: myapp/dev                 # Primary source

    # Pull specific key and rename it
    - secret: shared/stripe
      key: test_key
      as: STRIPE_SECRET_KEY

    # Pull specific key, keep original name
    - secret: shared/sendgrid
      key: API_KEY

    # Pull all keys from a shared secret (requires include_all: true)
    - secret: shared/datadog

  staging:
    - secret: myapp/staging
      aws:
        region: us-west-2               # Override region for this source
    - secret: shared/stripe
      key: live_key
      as: STRIPE_SECRET_KEY
    - secret: shared/datadog

  prod:
    - secret: myapp/prod

# Explicit mappings (highest precedence)
mapping:
  # Override DATABASE_URL for local Docker network
  DATABASE_URL: myapp/dev#DATABASE_URL_DOCKER

  # Pull from a different secret
  LEGACY_API_KEY: legacy-system/credentials#api_key
```

### Multi-Application Configuration

For monorepos or projects with multiple applications, use the `applications` block. Each application contains environments as ordered source lists:

```yaml
version: 1
default_application: core-api
default_environment: dev

aws:
  region: us-east-1

applications:
  core-api:
    dev:
      - secret: dev/myorg/core-api/app-secrets
        aws:
          profile: mycompany-dev
      - secret: shared/datadog
        key: api_key
        as: DD_API_KEY
    staging:
      - secret: staging/myorg/core-api/app-secrets
        aws:
          profile: mycompany-staging
      - secret: shared/datadog
        key: api_key
        as: DD_API_KEY

  worker:
    dev:
      - secret: dev/myorg/worker/app-secrets
      - secret: shared/worker-specific
    staging:
      - secret: staging/myorg/worker/app-secrets
      - secret: shared/worker-specific
    mapping:
      WORKER_QUEUE: shared/queues#worker_url

# Global mappings (apply to all applications)
mapping:
  LEGACY_KEY: legacy-system/creds#api_key
```

Run with the `--app` flag:

```bash
# Use default application from config
envctl run -- make dev

# Specify application
envctl -a core-api -e dev run -- go run ./cmd/server
envctl -a worker -e staging run -- python worker.py

# Validate specific application
envctl validate -a core-api
```

When using applications:
- Each environment is a source list (same format as legacy mode)
- App-level `mapping` entries apply to all environments for that app
- Global `mapping` entries apply to all applications
- Both `--app/-a` and `--env/-e` flags support shell completion

### Mappings-Only Mode (Default)

By default, envctl only injects explicitly mapped keys. This is recommended because AWS secrets often use `snake_case` keys (e.g., `database_url`) while applications expect `SCREAMING_SNAKE_CASE` environment variables (e.g., `DATABASE_URL`).

To include all keys from the primary secret, set `include_all: true`:

```yaml
version: 1
default_environment: dev
include_all: true       # Global setting

environments:
  dev:
    secret: myapp/dev   # Single-source shorthand (mapping format)
```

Or set per-environment in the mapping format:

```yaml
environments:
  dev:
    secret: myapp/dev
    include_all: true   # Per-environment override
```

You can also use the `--include-all` CLI flag to override at runtime:

```bash
envctl run --include-all -- make dev
```

### Configuration Precedence

When resolving environment variables, sources are applied in this order (later wins):

**With `include_all: true` (all keys mode):**
1. Primary source (first entry in source list) — lowest priority
2. Additional source entries (in order; later overrides earlier)
3. Global `mapping` entries
4. App-level `mapping` entries (if using applications)
5. Command-line `--set` overrides — highest priority

**Default (mappings-only mode):**
1. Source entries with explicit `key`/`keys` (in order)
2. Global `mapping` entries
3. App-level `mapping` entries
4. Command-line `--set` overrides — highest priority

In mappings-only mode, source entries without a `key` or `keys` field (other than the primary) will error. The primary source is silently skipped when it has no explicit keys.

### AWS Secret Format

Secrets in AWS Secrets Manager can be JSON objects or plain text:

**JSON secrets (multiple key-value pairs):**
```json
{
  "DATABASE_URL": "postgres://user:pass@host:5432/db",
  "REDIS_URL": "redis://localhost:6379",
  "API_KEY": "sk-..."
}
```

Values that aren't strings come back as their JSON text: `5432` as `5432`, `true` as `true`, and a nested object as its JSON. `null` comes back empty.

**Plain text secrets (single value):**
```
my-redis-password
```

Plain text secrets are exposed as a single key named `_value`. Use the `key` and `as` fields to rename it:

```yaml
environments:
  dev:
    - secret: myapp/dev
    - secret: myapp/redis-password
      key: _value
      as: REDIS_PASSWORD
```

### Secret Reference Syntax

For `mapping` entries, use the syntax:

```
secret_name#key_name
```

Examples:
- `myapp/dev#DATABASE_URL` - key `DATABASE_URL` from secret `myapp/dev`
- `shared/datadog#api_key` - key `api_key` from secret `shared/datadog`

### File Sinks

Some secrets are consumed as files, not environment variables: SAML keypairs
and IdP metadata, TLS certificates, kubeconfigs, service-account JSON. A
source with a `file:` block is written to disk and only its **path** is
exported.

```yaml
version: 1

applications:
  asgard-api:
    files_dir_as: ASGARD_SAML_DIR         # optional: exports the run directory
    local-saml:
      - secret: BACstack Local - Asgard API
      - secret: dev/bacstack/asgard-api/saml_sp_key
        backend: aws
        file:
          name: sp.key                     # written under the run directory
          mode: "0600"                     # default
          path_as: APP_SAML_KEY_FILE       # exports the path, never the content
      - secret: dev/bacstack/asgard-api/saml_sp_cert
        backend: aws
        file: { name: sp.crt, mode: "0644", path_as: APP_SAML_CERT_FILE }
      - secret: dev/bacstack/asgard-api/saml_idp_metadata
        backend: aws
        file: { name: google-idp-metadata.xml, path_as: APP_SAML_IDP_METADATA_FILE }
```

| Field | Meaning |
|---|---|
| `file.name` | Bare filename. The sink is **ephemeral**: `envctl run` writes it into a fresh directory under `$TMPDIR` (mode 0700) and removes the directory when the command exits. |
| `file.path` | Explicit path (`~` and `${VAR}` expand, relative paths resolve against the config file). The sink is **persistent** and survives the run. `envctl clean` removes it. |
| `file.mode` | Octal string, default `"0600"`. |
| `file.path_as` | Required. The environment variable that receives the absolute path. |
| `files_dir_as` | Application or global. Exports the ephemeral run directory so a whole set can be bind-mounted. |

Exactly one of `name` or `path` is set. A `file:` block can't be combined
with `keys:` or `as:`, because both would put content in the environment.

**What gets written.** With `key:`, the sink holds that one field. Without
`key:`, the sink holds the AWS secret byte-for-byte: plain text keeps its
trailing newline, a JSON secret stays JSON (a whole kubeconfig or
service-account file). 1Password sources need `key:` because the CLI returns
fields, not raw items.

**Persistent paths inside a repo.** envctl refuses to write a `file.path`
that sits inside a git worktree unless git reports it as ignored. Coding
agents, indexers, `find`, zip and screen shares all ignore `.gitignore`, so
prefer a location outside the repo such as `~/.config/<app>/`.

**Which commands write sinks.**

| Command | Ephemeral (`name`) | Persistent (`path`) |
|---|---|---|
| `run` | Written, exported, removed on exit | Written, left in place |
| `env`, `export`, `get` | Skipped with a stderr warning | Written, path variable included |
| `list` | Shown as `KEY_FILE (from: file:<secret>)` | Same |
| `validate` | Fetched, size and mode reported | Same, plus the check-ignore rule |
| `clean` | n/a | Removed (`--all` sweeps every app and env) |

**Linux containers.** The run directory is always 0700. A container whose
uid differs from your host user can't traverse it. Run the container as your
uid, or use a persistent `path` you control. `TMPDIR=/dev/shm envctl run ...`
keeps ephemeral sinks off disk entirely on Linux.

### Cache Configuration

Configure caching behavior in your `.envctl.yaml`:

```yaml
version: 1
default_environment: dev

environments:
  dev:
    secret: myapp/dev

# Cache settings (all optional)
cache:
  enabled: true       # Enable/disable caching (default: true)
  ttl: "15m"          # Cache duration (default: 15m)
  backend: "auto"     # Backend: auto, keyring, file, none
```

#### Cache Backends

| Backend | Description |
|---------|-------------|
| `auto` | Automatically selects the best available backend (default) |
| `keyring` | Uses OS keyring (macOS Keychain, Linux secret-service) |
| `file` | Uses AES-256 encrypted files in `~/.cache/envctl/` |
| `none` | Disables caching |

## Caching

envctl caches secrets locally to improve performance and reduce AWS API calls. Caching is enabled by default with a 15-minute TTL.

### How It Works

1. **First request**: Fetches secret from AWS, stores encrypted in local cache
2. **Subsequent requests**: Returns cached value if still valid (within TTL)
3. **Expiration**: After TTL expires, next request fetches fresh data from AWS

Entries are separated by region and by where AWS credentials come from: the profile, the `AWS_ACCESS_KEY_ID` keys or a web identity role. Two profiles in one region never share an entry.

### Security

Cached secrets are stored securely:

- **Keyring backend**: Uses OS-level credential storage (macOS Keychain, Linux secret-service)
- **File backend**: AES-256-GCM encryption with machine-derived keys
- **No plaintext**: Cached secrets are never stored in plaintext on disk. The one deliberate exception is a [file sink](#file-sinks): the file itself is plaintext, written 0600 inside a 0700 directory under `$TMPDIR` and removed when `envctl run` exits, unless you opt into a persistent `path`
- **Auto-disabled**: Caching is automatically disabled when running as root

### Cache Control

```bash
# Bypass cache for a single command
envctl run --no-cache -- make dev

# Force refresh (fetch from AWS and update cache)
envctl run --refresh -- make dev

# Check cache status
envctl cache status

# Clear all cached secrets
envctl cache clear
```

## AWS Setup

### Authentication

envctl uses the standard AWS SDK credential chain:

1. Environment variables (`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`)
2. Shared credentials file (`~/.aws/credentials`)
3. IAM role (if running on EC2/ECS)
4. SSO credentials (`aws sso login`)

```bash
# Using AWS SSO (recommended)
aws sso login
envctl run -- make dev

# Using environment variables
export AWS_ACCESS_KEY_ID=...
export AWS_SECRET_ACCESS_KEY=...
envctl run -- make dev

# Using named profile (via environment)
export AWS_PROFILE=my-profile
envctl run -- make dev

# Using named profile (via config - preferred)
# In .envctl.yaml:
#   aws:
#     profile: my-profile
#   environments:
#     dev:
#       secret: myapp/dev
envctl run -- make dev
```

### Required IAM Permissions

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "secretsmanager:GetSecretValue"
      ],
      "Resource": [
        "arn:aws:secretsmanager:*:*:secret:myapp/*",
        "arn:aws:secretsmanager:*:*:secret:shared/*"
      ]
    }
  ]
}
```

### Creating Secrets in AWS

```bash
# Create a new secret
aws secretsmanager create-secret \
  --name myapp/dev \
  --secret-string '{"DATABASE_URL":"postgres://localhost/myapp","API_KEY":"dev-key"}'

# Update an existing secret
aws secretsmanager put-secret-value \
  --secret-id myapp/dev \
  --secret-string '{"DATABASE_URL":"postgres://localhost/myapp","API_KEY":"new-key"}'
```

## 1Password Setup

### Prerequisites

1. **Install 1Password desktop app**

2. **Install 1Password CLI:**
   ```bash
   # macOS
   brew install --cask 1password-cli

   # Linux - see https://developer.1password.com/docs/cli/get-started/
   ```

3. **Enable CLI integration:**
   - Open 1Password → Settings → Developer
   - Enable "Integrate with 1Password CLI"

4. **Verify setup:**
   ```bash
   op account list
   op vault list
   ```

### Configuration

The backend is determined by the presence of a `1pass:` block (there is no `backend` field at the root level):

```yaml
version: 1

1pass:
  vault: Development        # Default vault name
  account: my-team          # Optional: for multi-account setups

default_environment: dev

environments:
  dev:
    secret: My App Dev Secrets      # 1Password item name
  staging:
    secret: My App Staging Secrets
```

#### Using Both Backends

When both `aws:` and `1pass:` are configured globally, you must set `default_backend` to declare which backend sources use by default. Use the `backend:` field on individual source entries to route to the other backend:

```yaml
version: 1

aws:
  region: us-east-1

1pass:
  vault: Development
  account: my-team

default_backend: 1pass              # Required when both backends configured

environments:
  dev:
    - secret: My App Dev            # Uses 1pass (default_backend)
    - secret: dev/app/db-creds      # Routes to AWS
      backend: aws
      keys:
        - key: db_host
          as: DATABASE_HOST
        - key: db_pass
          as: DATABASE_PASSWORD
```

#### Source Entry Options

Each source in the environment list supports:

| Field | Description |
|-------|-------------|
| `secret` | Required. Secret reference (name, path, or `op://` URI) |
| `key` | Extract a single key from the secret |
| `as` | Rename the extracted key |
| `keys` | Extract multiple keys (mutually exclusive with `key`) |
| `backend` | Routing hint: `aws` or `1pass` (when `default_backend` is set) |
| `aws` | Inline AWS config override (`region`, `profile`) |
| `1pass` | Inline 1Password config override (`vault`, `account`) |

The `keys` field is an array of `{key, as}` pairs for extracting multiple keys from a single secret:

```yaml
- secret: shared/database
  keys:
    - key: db_host
      as: DATABASE_HOST
    - key: db_user
      as: DATABASE_USER
    - key: db_pass          # 'as' is optional; defaults to key name
```

### How 1Password Items Map to Environment Variables

1Password item fields become environment variables:

```
1Password Item: "My App Secrets"
├── DATABASE_URL  →  DATABASE_URL=postgres://...
├── API_KEY       →  API_KEY=sk-...
└── REDIS_URL     →  REDIS_URL=redis://...
```

Field labels become variable names. Only non-empty fields with labels are included.

### Creating Items for envctl

You can create items via the 1Password app or CLI:

```bash
# Create a Secure Note with custom fields
op item create \
  --category="Secure Note" \
  --title="My App Dev Secrets" \
  --vault="Development" \
  'DATABASE_URL=postgres://localhost:5432/myapp' \
  'API_KEY=sk-dev-12345' \
  'REDIS_URL=redis://localhost:6379'
```

### Authentication

The 1Password backend uses biometric authentication via the desktop app:
- **macOS**: Touch ID
- **Windows**: Windows Hello
- **Linux**: System authentication via PolKit

No tokens or credentials to manage - just unlock 1Password once per session.

## Using envctl as a Go Library

The `resolve` package reads one secret from Go code. It needs no `.envctl.yaml`. You pass backend settings in code, and AWS values go through the same encrypted [cache](#caching) as the CLI.

```bash
go get github.com/sentiolabs/envctl/resolve
```

```go
import "github.com/sentiolabs/envctl/resolve"

dbURL, err := resolve.Secret(ctx, resolve.Ref{
	Backend: resolve.AWS,
	Secret:  "myapp/prod",
	Key:     "DATABASE_URL",
}, resolve.Options{
	AWS:     resolve.AWSOptions{Region: "us-east-1", Profile: "prod"},
	NoCache: true,
})
switch {
case errors.Is(err, resolve.ErrNotSignedIn):
	// AWS SSO session expired or 1Password locked
case errors.Is(err, resolve.ErrNotFound), errors.Is(err, resolve.ErrKeyNotFound):
	// wrong secret or key name
}
```

`Ref` takes the same parts as `secret_name#key_name`, plus the backend:

| Backend | `Secret` | Empty `Key` returns |
|---------|----------|---------------------|
| `resolve.AWS` | Secret name or ARN | The stored value verbatim |
| `resolve.OnePassword` | `item`, `vault/item` or `op://vault/item[/section]/field` | The field named in `Secret`, else `ErrKeyRequired` |

A 1Password `Ref` names its field in `Secret` or in `Key`, not both.

Empty `AWSOptions` fields fall back to the AWS SDK's default chain. `OnePasswordOptions` sets the default vault and the account.

AWS values are cached by default with a 15-minute TTL. Set `NoCache` to skip the cache, or `CacheTTL` to change the TTL per call. A shorter `CacheTTL` also ignores cached values older than that TTL, and a negative one skips the cache. Entries are separated by region and by the credentials the SDK resolves: the access key ID for static keys, or the account for SSO and assume-role credentials. A call skips the cache when neither is known, and a cache hit still needs valid AWS credentials.

1Password values aren't cached unless you set `OnePasswordOptions.Cache`. A cached value skips 1Password's unlock prompt until it expires. Caching also needs a known account (`Account`, `OP_ACCOUNT` or `OP_SERVICE_ACCOUNT_TOKEN`), and entries are separated by account and vault.

Errors are `*resolve.Error` values. Match them with `errors.Is` against `ErrNotFound`, `ErrKeyNotFound`, `ErrKeyRequired`, `ErrNotSignedIn`, `ErrAccessDenied`, `ErrBackendUnavailable` (no `op` CLI) or `ErrInvalidRef`. A canceled or expired `ctx` matches `context.Canceled` or `context.DeadlineExceeded`.

## CLI Reference

### Global Flags

| Flag | Short | Description |
|------|-------|-------------|
| `--config` | `-c` | Config file path (default: `.envctl.yaml`) |
| `--app` | `-a` | Application name (default: from config) |
| `--env` | `-e` | Environment name (default: from config) |
| `--verbose` | `-v` | Enable verbose output |
| `--no-cache` | | Bypass secret cache for this request |
| `--refresh` | | Force refresh secrets and update cache |
| `--include-all` | | Include all keys from primary secret (override config) |

### Commands

#### `envctl run`

Run a command with secrets injected. Sources with a `file:` block are written to a per-run directory and their paths exported through `path_as`. See [File Sinks](#file-sinks).

```bash
envctl run [flags] -- command [args...]

Flags:
  --set KEY=VALUE   Override or add environment variable (repeatable)
```

#### `envctl env`

Output secrets in `.env` format.

```bash
envctl env [flags]

Flags:
  -o, --output FILE   Write to file instead of stdout
```

#### `envctl export`

Output secrets in various formats.

```bash
envctl export [flags]

Flags:
  --format FORMAT   Output format: env, shell, json (default: shell)
  --apps A,B        Export these applications as {"app": {"KEY": "VALUE"}};
                    needs --format json, can't be combined with --app
```

#### `envctl list`

List available secret keys.

```bash
envctl list [flags]

Flags:
  -q, --quiet   Show only key names (no sources)
```

#### `envctl get`

Get a single secret value.

```bash
envctl get KEY [flags]

Flags:
  --secret REF   Get from specific secret (format: secret_name#key)
```

#### `envctl edit`

Interactive TUI for browsing and editing secrets.

When `.envctl.yaml` exists, uses config-driven mode — navigates by application, environment, and secret references from the config. Use `--browse` to skip config-driven mode and browse all vaults/secrets directly.

```bash
envctl edit [flags]

Flags:
  --vault NAME   Pre-select vault (skip vault picker)
  --item NAME    Pre-select item (skip to field editor, requires --vault)
  --browse       Browse all vaults/secrets (skip config-driven mode)

Examples:
  envctl edit                                    # Config-driven mode
  envctl edit --browse                           # Browse all vaults
  envctl edit --app core-api --env local         # Skip to secret list
  envctl edit --vault BACstack --item "Core API" # Skip to field editor
```

Keybindings in the field editor:

| Key | Action |
|-----|--------|
| `enter` / `e` | Edit field value |
| `d` | Delete field (with confirmation) |
| `r` | Rename field key |
| `t` | Toggle concealed/text type (1Password only) |
| `n` | Add new field |
| `/` | Filter fields |
| `s` | Save pending changes |
| `Ctrl+U` / `Ctrl+D` | Page up / page down |
| `Esc` | Clear filter, or go back (with discard confirmation if unsaved) |
| `q` | Quit (with discard confirmation if unsaved) |

#### `envctl validate`

Validate configuration and backend connectivity.

```bash
envctl validate
```

#### `envctl init`

Create a starter configuration file.

```bash
envctl init [flags]

Flags:
  --secret NAME   Primary secret name for dev environment
```

#### `envctl completion`

Generate shell completion scripts.

```bash
envctl completion [bash|zsh]

Examples:
  envctl completion bash > /etc/bash_completion.d/envctl
  envctl completion zsh > "${fpath[1]}/_envctl"
  source <(envctl completion bash)
```

#### `envctl cache`

Manage the local secret cache.

```bash
# Show cache status and statistics
envctl cache status

# Clear all cached secrets
envctl cache clear
```

#### `envctl clean`

Remove persistent file sinks (`file.path`) for the selected application and
environment. Ephemeral sinks never need cleaning.

```bash
envctl clean
envctl clean -e staging
envctl clean --all      # every application and environment in the config
```

#### `envctl self update`

Update envctl to the latest version.

```bash
envctl self update [flags]

Flags:
  --check        Check for updates without installing
  -f, --force    Force reinstall even if up-to-date
  -y, --yes      Skip confirmation prompt

Examples:
  envctl self update          Update to latest version
  envctl self update --check  Check if an update is available
  envctl self update --force  Force reinstall
```

## Examples

### Monorepo Setup

```yaml
# services/api/.envctl.yaml
version: 1
default_environment: dev
environments:
  dev:
    - secret: monorepo/api/dev
    - secret: monorepo/shared/dev
```

```yaml
# services/worker/.envctl.yaml
version: 1
default_environment: dev
environments:
  dev:
    - secret: monorepo/worker/dev
    - secret: monorepo/shared/dev
```

### direnv Integration

Create `.envrc` in your project:

```bash
# .envrc
eval "$(envctl export)"
```

Then:

```bash
direnv allow
# Secrets auto-load when entering directory
```

### CI/CD Note

envctl is for **local development only**. In CI/CD and production:
- Use IAM roles attached to your compute (ECS tasks, Lambda, EC2)
- Access secrets directly via AWS SDK in your application
- Use AWS Secrets Manager's native integrations

## Security

- **Never logs secret values** - Only key names appear in verbose output
- **File sinks are ephemeral and 0600 by default** - Written to a per-run 0700 directory outside any repo, replaced atomically, removed on exit. Their content never reaches stdout. Only paths do
- **No shell expansion** - Commands are executed directly, preventing injection attacks
- **Memory hygiene** - Secret buffers are cleared after use on a best-effort basis. Go strings returned by backend SDKs may be copied by the runtime
- **File permission warnings** - Alerts if `.env` files have insecure permissions
- **Gitignore checks** - Warns if `.env` is not in `.gitignore`
- **Encrypted cache** - Cached secrets use AES-256-GCM encryption or OS keyring

## Troubleshooting

### "config file not found"

```bash
# Initialize a config file
envctl init --secret your-app/dev
```

### "AWS credentials not found"

```bash
# Check your AWS setup
aws sts get-caller-identity

# If using SSO, login first
aws sso login
```

### "secret not found"

```bash
# Verify the secret exists
aws secretsmanager describe-secret --secret-id myapp/dev

# Check the exact name in your config
cat .envctl.yaml
```

### "access denied"

Check your IAM permissions allow `secretsmanager:GetSecretValue` on the secret ARN.

### "invalid JSON format"

Ensure your AWS secret is a valid JSON object:

```bash
aws secretsmanager get-secret-value --secret-id myapp/dev --query SecretString --output text | jq .
```

### Stale cached secrets

If you've updated a secret in AWS and envctl is returning old values:

```bash
# Force refresh the cache
envctl run --refresh -- make dev

# Or clear the entire cache
envctl cache clear

# Or bypass cache entirely
envctl run --no-cache -- make dev
```

### Cache not working

```bash
# Check cache status
envctl cache status

# Common reasons cache is disabled:
# - Running as root user
# - CI environment detected
# - cache.enabled: false in config
```

## License

MIT
