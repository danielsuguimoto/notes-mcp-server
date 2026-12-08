# Notes MCP server

A local MCP server for development tasks, notes, and plans. The server records only text explicitly supplied to its tools; it does not scan repositories or automatically capture source files, conversation history, or secrets.

The implementation uses Go and the official [MCP Go SDK](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk/mcp). Go produces a single executable; the pure-Go SQLite driver avoids requiring a C compiler. The server exposes stdio only and never starts a network listener.

## Install and start

Install Go 1.26 or newer. In this directory:

```sh
go test ./...
go build -o "$HOME/notes-mcp-server" .
```

The binary is started by the MCP client, not as a separate background service. To run it directly for an MCP client, use `"$HOME/notes-mcp-server"`; it speaks MCP on stdin/stdout and logs errors to stderr. Its stdout is reserved for protocol messages.

On this installation, `devin mcp add --help` reports stdio, SSE, and HTTP transports; the installed CLI also lists existing stdio and URL servers. The [Devin MCP documentation](https://docs.devin.ai/cli/extensibility/mcp/configuration) identifies HTTP as Streamable HTTP, with legacy SSE fallback. To register this stdio server in the local Devin CLI user scope:

```sh
devin mcp add --scope user notes -- "$HOME/notes-mcp-server"
devin mcp list
```

The executable must exist at that absolute path on the machine where Devin launches it. The command changes your user-level Devin configuration; it is not run automatically. The documented CLI format is verified; an actual connection from this Desktop session to a newly registered server has not been verified. Check the server in Devin's MCP tools after registration. Cloud or other remote sessions may use different configuration and execution environments; confirm their configuration and executable location before relying on this command.

## Database and configuration

The default database is outside the repository:

| OS | Default |
| --- | --- |
| macOS | `~/Library/Application Support/notes-mcp-server/notes.sqlite3` |
| Linux and other Unix | `$XDG_DATA_HOME/notes-mcp-server/notes.sqlite3`, or `~/.local/share/notes-mcp-server/notes.sqlite3` |
| Windows | `%LOCALAPPDATA%\notes-mcp-server\notes.sqlite3` |

Set `NOTES_MCP_DB` to a file path, or pass `--db /absolute/path/notes.sqlite3` to override it. The flag takes precedence. Use an absolute path for a stable location. For example:

```sh
devin mcp add --scope user notes -- "$HOME/notes-mcp-server" --db "$HOME/notes-data/notes.sqlite3"
```

The server creates missing parent directories with mode `0700` and a new database with mode `0600` where supported. Existing directory and file permissions are not changed. SQLite uses WAL, foreign keys, and a 10-second busy timeout for concurrent local processes. Keep the database on a local filesystem that supports SQLite locking and shared memory; do not share it over a network filesystem or sync service.

Project identifiers are exact strings, not authorization boundaries. Agents with access to the database can read every project. Use a stable, non-secret identifier agreed upon by agents; a repository name alone may collide. Agent and session identifiers are optional exact-match labels.

## Tools

Every operation requires `project`. Record IDs are returned when records are created. Timestamps are UTC.

| Tool | Purpose |
| --- | --- |
| `create_task` | Create a task with `title`, optional `body`, `agent`, `session`, and `status`. |
| `update_task` | Change any supplied `title`, `body`, `status`, `agent`, or `session` using `id`. |
| `record_note` | Record a `title` and nonempty `body`, with optional `agent` and `session`. |
| `create_plan` | Create a `title` and ordered array of 1-100 step titles, with optional `body`, `agent`, and `session`. |
| `update_plan_step` | Set `status` using the plan `id` and `step_id`. |
| `get_record` | Retrieve a record using `id`; plans include their steps. |
| `list_records` | Filter by `kind`, `agent`, `session`, `status`, or literal `query` in title/body. |
| `archive_record` | Set `archived` to true to archive or false to restore. |
| `delete_record` | Permanently delete a record and its steps; requires `confirm: true` after an explicit user request. |

Task and step statuses are `pending`, `in_progress`, and `completed`. New tasks and steps default to `pending`. Lists exclude archived records unless `include_archived` is true. `limit` defaults to 20 and is capped at 100; `offset` defaults to zero. Results are ordered by update time, newest first, then ID. Offset pagination can shift when records change. Search uses SQLite's built-in `lower`, which is ASCII case-insensitive by default, and treats `%` and `_` literally.

Example tool calls (arguments shown as JSON):

```json
{"project":"example-service","agent":"devin","session":"session-1","title":"Fix checkout","body":"Investigate failing assertion"}
```

Pass that object to `create_task`. To search notes:

```json
{"project":"example-service","kind":"note","query":"checkout","limit":10}
```

Pass that object to `list_records`. To create a plan:

```json
{"project":"example-service","title":"Checkout fix","steps":["Reproduce","Implement","Test"]}
```

Pass that object to `create_plan`, then use the returned plan and step IDs with `update_plan_step`:

```json
{"project":"example-service","id":"PLAN_ID","step_id":"STEP_ID","status":"completed"}
```

## Agent guidance

Add the following to an agent guidance file if desired:

```text
Use the notes MCP server for temporary development tasks, plans, and concise
notes when available. Choose a stable project identifier and include the agent
and session identifiers when known. Search existing records before duplicating
them; update task and plan-step statuses as work progresses. Record only the
minimum useful information, never credentials, secrets, or complete source
files. Archive or delete records only when explicitly requested. Continue to
create repository files that are deliverables or are needed to build, run, or
test the project. If the server is unavailable, follow the user's guidance for
tracking work rather than silently losing important context.
```

## Backup and restore

The database may have `-wal` and `-shm` sidecars while active. Do not copy only the main database file while a server is running. With the SQLite CLI installed, create a consistent online backup:

```sh
sqlite3 "/absolute/path/notes.sqlite3" ".backup '/absolute/path/notes-backup.sqlite3'"
```

Protect backups like the original database. To restore without replacing the current database, stop all server processes and restore into a new, unused path:

```sh
sqlite3 "/absolute/path/restored-notes.sqlite3" ".restore '/absolute/path/notes-backup.sqlite3'"
```

Start the server with `--db /absolute/path/restored-notes.sqlite3` and verify its records. If replacing the original instead, back it up first and account for its WAL/SHM sidecars. Restoration over an existing database replaces current data.

## Remote environments and limits

Stdio starts the binary where the MCP client runs, and SQLite is local to that host. A remote Devin environment will not automatically see the database on your Mac, and separate machines will have separate records. This server does not provide remote transport, authentication, encryption, replication, or multi-host synchronization. For remote access, use a separately designed authenticated service or an appropriately secured connection; do not expose this stdio server or SQLite file directly on the network.

SQLite contents are not encrypted by this server. Avoid sensitive information; the server cannot detect every secret supplied by an agent. Text limits reduce accidental bulk storage but are not secret detection. Archived records remain on disk, and deleting records does not guarantee secure erasure from database pages, WAL files, backups, or filesystem snapshots.
