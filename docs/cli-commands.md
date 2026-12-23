# CLI Commands

ntnsync provides commands for syncing Notion content to a local git repository.

## Global Flags

| Flag | Env Var | Description |
|------|---------|-------------|
| `--token` | `NOTION_TOKEN` | Notion API token (required) |
| `--store-path`, `-s` | `NTN_DIR` | Git repository path (default: `notion`) |
| `--verbose` | | Enable debug logging |

## Logging Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `NTN_LOG_FORMAT` | `text` | Log output format: `text` (human-readable) or `json` (structured) |

**`NTN_LOG_FORMAT`**: Controls log output format.
- `text` (default): Human-readable text format suitable for development
- `json`: JSON-formatted structured logs for CI/CD, log aggregation, and monitoring

**Examples**:
```bash
# Default text format
./ntnsync sync -v

# JSON format for CI/CD pipelines
NTN_LOG_FORMAT=json ./ntnsync sync -v
```

**JSON output example**:
```json
{"time":"2026-01-24T10:30:45Z","level":"INFO","msg":"Starting sync"}
{"time":"2026-01-24T10:30:46Z","level":"DEBUG","msg":"Processing page","page_id":"abc123"}
```

## Performance Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `NTN_BLOCK_DEPTH` | `0` | Maximum depth for block discovery (0 = unlimited) |
| `NTN_QUEUE_DELAY` | `0` | Delay between processing queue files (e.g., `5s`, `1m`) |
| `NTN_MAX_FILE_SIZE` | `512KB` | Maximum file size to download |

**`NTN_BLOCK_DEPTH`**: Limits how deeply nested blocks are fetched.
- `0` (default): Fetch all nested blocks (unlimited depth)
- Positive integer: Stop exploring at that depth level
- When limited, adds `simplified_depth: N` to page frontmatter

**Examples**:
```bash
# Limit to 3 levels of nesting
NTN_BLOCK_DEPTH=3 ./ntnsync sync

# Fast sync with shallow block fetching
NTN_BLOCK_DEPTH=2 ./ntnsync sync --max-pages 100
```

## Commit/Push Environment Variables

Git commit and push behavior is controlled via environment variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `NTN_COMMIT` | `false` | Enable automatic git commit after changes |
| `NTN_COMMIT_PERIOD` | `0` | Commit periodically during sync (e.g., `30s`, `1m`, `5m`) |
| `NTN_PUSH` | auto | Push to remote after commits |

**`NTN_COMMIT`**: Set to `true`, `1`, or `yes` to enable commits.

**`NTN_COMMIT_PERIOD`**: When set to a duration (e.g., `1m`), commits are made periodically during long sync operations. This also implicitly enables `NTN_COMMIT`.

**`NTN_PUSH`**: Controls whether to push after commits.
- Defaults to `true` when `NTN_GIT_URL` is set (remote mode)
- Defaults to `false` when `NTN_GIT_URL` is not set (local mode)
- Can be explicitly set to `true` to push to local repo's configured remote
- Set to `false` to commit locally without pushing

**Examples**:
```bash
# Commit and push (when NTN_GIT_URL is set)
NTN_COMMIT=true ./ntnsync sync

# Commit but don't push
NTN_COMMIT=true NTN_PUSH=false ./ntnsync sync

# Periodic commits during long sync
NTN_COMMIT_PERIOD=1m ./ntnsync sync
```

## Root Page Configuration

Root pages are configured in `root.md` at the repository root. This file uses a task list format with interactive checkboxes:

```markdown
# Root Pages

- [x] **tech**: https://notion.so/Wiki-2c536f5e48f44234ad8d73a1a148e95d
- [x] **product**: https://notion.so/Product-Specs-abc123def456
- [ ] **archive**: https://notion.so/Old-Docs-disabled123
```

**Entry format**: `- [x] **folder**: url`
- Checkbox (`[x]` enabled, `[ ]` disabled) - clickable in GitHub
- `**folder**`: Target folder name for the root page and its children
- `url`: Notion page or database URL

**Behavior**:
- On every command (pull, sync, list, status), `root.md` is reconciled with registries
- Disabled roots (`[ ]`) are skipped during pull and sync
- Duplicate page IDs are automatically removed
- File is created with template if it doesn't exist

## Commands

### get

Fetch a single page without marking it as root.

```bash
ntnsync get <page_id_or_url> [--folder FOLDER]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--folder`, `-f` | auto-detect | Target folder (optional) |

**Behavior**:
- Fetches single page with `is_root: false`
- Auto-detects folder by tracing parent chain to existing root
- Fetches missing parent pages recursively
- Places page in correct hierarchy location
- Queues child pages

**Use cases**:
- Fetch specific page deep in hierarchy
- Recover a deleted page
- Add page that's part of existing tree

### scan

Re-scan a page to discover all children.

```bash
ntnsync scan <page_id_or_url>
```

**Behavior**:
- Re-scans existing page for all child pages
- Finds pages not yet tracked locally
- Queues new children with type `init`
- Reports statistics (total, new, already tracked)

**Use cases**:
- Discover pages added after initial sync
- Re-scan after reorganizing in Notion
- Ensure all descendants are tracked

### pull

Queue changed pages for syncing.

```bash
ntnsync pull [options]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--folder`, `-f` | all | Filter to specific folder |
| `--since`, `-s` | last pull | Time override (e.g., `24h`, `7d`, `30d`) |
| `--max-pages`, `-n` | 0 | Limit pages queued (0 = unlimited) |
| `--all` | false | Include undiscovered pages |
| `--dry-run` | false | Preview without modifying |
| `--verbose` | false | Detailed logging |

**Behavior**:
- Fetches pages changed since last pull
- Queues them with type `update` and timestamps
- Stores `last_pull_time` in state.json
- Default mode: checks only tracked pages
- `--all` mode: discovers new accessible pages
- Stops early when reaching `oldest_pull_result`

**Note**: First pull requires `--since` flag (no previous pull time).

**Examples**:
```bash
ntnsync pull --since 24h --folder tech
ntnsync pull --all --max-pages 100 --dry-run
ntnsync pull -s 7d -n 500
```

### sync

Process the queue and download pages.

```bash
ntnsync sync [options]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--folder`, `-f` | all | Sync only specific folder |
| `--max-pages`, `-n` | 0 | Max pages to process (0 = unlimited) |
| `--max-files`, `-w` | 0 | Max markdown files to write (0 = unlimited) |
| `--max-time`, `-t` | 0 | Duration limit (e.g., `30s`, `5m`, `1h`) |
| `--stop-after` | | Alias for `--max-time` |
| `--max-queue-files`, `-q` | 0 | Max queue files to process |

**Behavior**:
- Processes queue entries in `.notion-sync/queue/`
- Downloads pages recursively
- Fetches parents first for proper structure
- Type `init`: skips if exists and current
- Type `update`: compares timestamps, skips unchanged
- Remaining queue entries stay for next sync
- Creates git commit if `NTN_COMMIT=true`
- Commits periodically if `NTN_COMMIT_PERIOD` is set

**Examples**:
```bash
ntnsync sync --max-pages 100
ntnsync sync --folder tech -t 10m
NTN_COMMIT=true ntnsync sync -n 50 -w 20
NTN_COMMIT_PERIOD=1m ntnsync sync  # Periodic commits during long sync
```

### list

List folders and pages.

```bash
ntnsync list [--folder FOLDER] [--tree]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--folder`, `-f` | all | List specific folder only |
| `--tree` | false | Show hierarchical structure |

**Output**:
- Lists all folders and their pages
- Shows root page count, total pages, orphaned count
- `--tree` shows parent-child hierarchy

### status

Show sync status and queue statistics.

```bash
ntnsync status [--folder FOLDER]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--folder`, `-f` | all | Show specific folder status |

**Output**:
- Folder and page counts
- Last sync time
- Queue statistics (pending pages by type and folder)
- Queue file details

### cleanup

Delete orphaned pages not tracing to root.md.

```bash
ntnsync cleanup [--dry-run]
```

| Flag | Default | Description |
|------|---------|-------------|
| `--dry-run` | false | Preview only, don't delete anything |

**Behavior**:
- Reconciles root.md first
- Lists all page registries
- Traces each page to its root
- Deletes pages whose root is not in root.md
- Removes both markdown files and registry files

**Use cases**:
- Clean up after removing entries from root.md
- Remove orphaned pages from reorganization
- Prune pages from deleted root hierarchies

**Examples**:
```bash
ntnsync cleanup --dry-run    # Preview what would be deleted
ntnsync cleanup              # Delete orphaned pages
```

### reindex

Rebuild registry files from markdown files.

```bash
ntnsync reindex [--dry-run]
ntnsync reindex --compact [--dry-run]   # one-shot migration to the sharded index
```

| Flag | Default | Description |
|------|---------|-------------|
| `--dry-run` | false | Preview changes without modifying |
| `--compact` | false | Migrate legacy per-record registry files into the sharded index |

**Behavior**:
- Scans all markdown files recursively
- Parses frontmatter for metadata
- Rebuilds the page registries in `.notion-sync/ids/page/{shard}.jsonl`
- Handles duplicates by keeping latest `last_edited`
- Deletes older duplicate files
- Normalizes page IDs

**Use cases**:
- Recover from deleted registry files
- Fix corrupted registry data
- Clean up duplicate pages

#### reindex --compact

One-shot migration of a repository still using the old layout (one JSON file per
page, file and user in a single flat `.notion-sync/ids/` directory) to the
sharded index. It reads every `page-*.json`, `file-*.json`, `user-*.json` (and
the oldest `{id}.json` form), writes the shards, deletes the legacy files and
commits — all in a single commit.

Safe to run at any time: readers keep resolving the legacy locations until the
migration commit lands, and running it again on an already-compact repository
does nothing.
- Rebuild after manual file edits

### remote

Manage remote git repository configuration.

```bash
ntnsync remote show
ntnsync remote test
```

**Subcommands**:

| Subcommand | Description |
|------------|-------------|
| `show` | Display current remote configuration from environment variables |
| `test` | Test connection to remote repository |

**Environment Variables**:

| Variable | Description |
|----------|-------------|
| `NTN_GIT_URL` | Remote git repository URL (HTTPS or SSH) |
| `NTN_GIT_PASS` | Git password/token for HTTPS authentication |
| `NTN_GIT_BRANCH` | Branch name (default: `main`) |
| `NTN_QUEUE_BRANCH` | Optional separate branch for the sync queue (`.notion-sync/queue`). Empty = disabled |
| `NTN_GIT_USER` | Git commit author name (default: `ntnsync`) |
| `NTN_GIT_EMAIL` | Git commit author email (default: `ntnsync@localhost`) |
| `NTN_STORAGE` | Storage mode: `local`, `remote` or `github` (auto-detected as `local`/`remote` from `NTN_GIT_URL`) |
| `NTN_GIT_DEPTH` | Shallow clone/fetch depth (default: `1`). `0` fetches full history |
| `NTN_COMPACT_THRESHOLD` | Disk usage, in % of the volume, above which the local clone is replaced by a fresh one after a push (default: `50`). `0` disables it |

**`NTN_COMPACT_THRESHOLD`**: go-git never packs nor prunes, so the local clone only grows with every periodic commit and pull. After a successful push, if the volume holding the clone is used above this percentage, ntnsync clones the remote next to the store (`<dir>.compact`), swaps it in and deletes the old clone. It only does so when everything is pushed and the working tree is clean, at most once an hour, and not when the store directory is itself a mount point (mount its parent instead). The fresh clone needs room next to the old one, hence the 50% default.

**`NTN_GIT_DEPTH`**: Controls how much git history is cloned and kept in sync.
- `1` (default): Shallow clone/fetch — only the latest commit. ntnsync never
  reads history, so this significantly reduces clone time and memory usage on
  large repositories.
- `0`: Full history (opt-out of shallow cloning).
- Any other positive integer: Keep that many commits of history.
- Applies to the initial clone and to subsequent pulls/fetches, including the
  queue branch clone when `NTN_QUEUE_BRANCH` is set.
- An unset or malformed value falls back to the default (`1`) rather than
  failing startup.

**Other writers on the branch** (`remote` mode): when the remote branch moved
under ntnsync (a Renovate or human commit), a push or pull fetches the new tip
and replays the local changes on top of it as one commit. On a path changed on
both sides the local copy wins; remote changes to other paths are kept. If the
clone still cannot be pushed, it is flagged and the next start deletes the
local directory and clones again (unpushed local commits are lost). A clone
whose `HEAD` cannot be read is replaced the same way.

**`NTN_STORAGE=github`**: Opt-in backend that talks to the GitHub Git Data API
directly — no clone, no working tree, no local filesystem writes. `reindex`,
`cleanup` and `list --tree` are not supported in this mode and fail fast naming
it. See [GitHub API storage](github-storage.md).

**`NTN_QUEUE_BRANCH`**: When set, the rapidly-churning sync queue (`.notion-sync/queue`)
is committed to a separate branch instead of the main branch. Page content,
`.notion-sync/ids` registries and `.notion-sync/state.json` stay on `NTN_GIT_BRANCH`.
This keeps the main branch history clean (only meaningful content/registry commits)
while the noisy per-page "queued page" commits are isolated on the queue branch.
The branch is created automatically if it does not exist on the remote.

**Examples**:
```bash
# Show current configuration
ntnsync remote show

# Test connection to remote
NTN_GIT_URL=https://github.com/user/docs.git NTN_GIT_PASS=$TOKEN ntnsync remote test
```

### serve

Start a webhook server to receive Notion events for real-time sync.

```bash
ntnsync serve [options]
```

| Flag | Env Var | Default | Description |
|------|---------|---------|-------------|
| `--port`, `-p` | `NTN_WEBHOOK_PORT` | `8080` | HTTP port to listen on |
| `--secret` | `NTN_WEBHOOK_SECRET` | | Webhook secret for signature verification |
| `--path` | `NTN_WEBHOOK_PATH` | `/webhooks/notion` | Webhook endpoint path |
| `--auto-sync` | `NTN_WEBHOOK_AUTO_SYNC` | `true` | Automatically sync after receiving events |
| `--sync-delay` | `NTN_WEBHOOK_SYNC_DELAY` | `0` | Debounce delay before processing (e.g., `5s`) |

**Behavior**:
- Listens for Notion webhook events
- Queues changed pages when events arrive
- Automatically triggers sync if `--auto-sync` is enabled
- Verifies webhook signatures when `--secret` is configured
- Uses debouncing with `--sync-delay` to batch rapid changes

**Security**:
- Always configure `--secret` in production for signature verification
- Without a secret, any request can trigger syncs

**Examples**:
```bash
# Start webhook server on port 8080
ntnsync serve

# With signature verification and custom port
ntnsync serve --port 3000 --secret $WEBHOOK_SECRET

# With debounce delay for batching changes
ntnsync serve --sync-delay 10s

# Disable auto-sync (queue only)
ntnsync serve --auto-sync=false
```

## Webhook Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `NTN_WEBHOOK_PORT` | `8080` | HTTP port for webhook server |
| `NTN_WEBHOOK_SECRET` | | Secret for signature verification |
| `NTN_WEBHOOK_PATH` | `/webhooks/notion` | Webhook endpoint path |
| `NTN_WEBHOOK_AUTO_SYNC` | `true` | Auto-sync after receiving events |
| `NTN_WEBHOOK_SYNC_DELAY` | `0` | Debounce delay before processing |

## Typical Workflows

### First-time sync

```bash
# 1. Create root.md with your root pages
cat > root.md << 'EOF'
# Root Pages

- [x] **tech**: https://www.notion.so/Wiki-2c536f5e...
EOF

# 2. Pull to queue all pages (use --since for first pull)
ntnsync pull --since 30d

# 3. Sync the queue (with commit)
NTN_COMMIT=true ntnsync sync
```

### Incremental updates

```bash
# 1. Pull changes since last sync
ntnsync pull --folder tech

# 2. Sync the queue (with commit and push)
NTN_COMMIT=true ntnsync sync --folder tech
```

### Add specific page to existing tree

```bash
# Auto-detects folder from parent chain
ntnsync get https://www.notion.so/SpecificPage-abc123

# Sync the page and its children (with commit)
NTN_COMMIT=true ntnsync sync
```

### CI/CD automated sync

```bash
# Set environment variables for automated operation
export NTN_COMMIT=true
export NTN_GIT_URL=https://github.com/user/docs.git
export NTN_GIT_PASS=$GITHUB_TOKEN

# Pull and sync - commits and pushes automatically
ntnsync pull --since 2h
ntnsync sync
```

### Real-time sync with webhooks

```bash
# Set up environment
export NOTION_TOKEN=secret_xxx
export NTN_COMMIT=true
export NTN_GIT_URL=https://github.com/user/docs.git
export NTN_GIT_PASS=$GITHUB_TOKEN
export NTN_WEBHOOK_SECRET=$WEBHOOK_SECRET

# Start webhook server
ntnsync serve --port 8080 --sync-delay 5s
```

Configure your Notion integration to send webhooks to `https://your-server:8080/webhooks/notion`.
