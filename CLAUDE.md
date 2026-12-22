# Claude Code Guidelines

## Documentation

See `docs/` for detailed documentation:
- [CLI Commands](docs/cli-commands.md) - All commands with flags and examples
- [File Architecture](docs/file-architecture.md) - Directory structure, registries, queue system
- [GitHub API storage](docs/github-storage.md) - The opt-in `NTN_STORAGE=github` backend
- [Markdown Conversion](docs/markdown-conversion.md) - How Notion blocks become markdown
- [Development](docs/development.md) - Logging, code organization, building

## Quick Reference

**Root pages are configured in `root.md`**:
```markdown
# Root Pages

- [x] **tech**: https://notion.so/Wiki-abc123
- [ ] **product**: https://notion.so/Specs-def456
```

**Common commands**:
```bash
./ntnsync pull --since 24h                      # Queue changed pages
./ntnsync sync                                  # Process queue
NTN_COMMIT=true ./ntnsync sync                  # Process queue, commit
./ntnsync list --tree                           # Show page hierarchy
./ntnsync cleanup --dry-run                     # Preview orphaned pages
```

**Storage backend**:
- `NTN_STORAGE=local|remote|github` - `github` is the opt-in clone-free GitHub API
  backend; `reindex`, `cleanup` and `list --tree` are unsupported there and fail fast

**Commit/Push environment variables**:
- `NTN_COMMIT=true` - Enable automatic git commit after changes
- `NTN_COMMIT_PERIOD=1m` - Commit periodically during sync (e.g., every 1 minute)
- `NTN_PUSH=true/false` - Push to remote (defaults to true when `NTN_GIT_URL` is set)
- `NTN_COMPACT_THRESHOLD=50` - Replace the local clone with a fresh one after a push once its volume is used above this % (`0` disables)
- `NTN_QUEUE_BRANCH=queue` - Commit `.notion-sync/queue` to a separate branch (ids/state/content stay on the main branch); auto-created if missing

**Logging environment variables**:
- `NTN_LOG_FORMAT=text|json` - Log format (default: text, use json for CI/CD)

**Performance environment variables**:
- `NTN_BLOCK_DEPTH=N` - Limit block discovery depth (default: 0 = unlimited)

**Key concepts**:
- File paths never change when pages are renamed
- Queue types: `init` (skip if exists) vs `update` (always process)
- Databases are pages with `notion_type: database`

**Plans**: Write plan files to `specs/YYYY-MM-DD-<name>.md`
