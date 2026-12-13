# 115driver

A comprehensive Go library, CLI tool, and MCP server for [115 cloud storage](https://115.com). It provides a full-featured driver for 115.com's API, supporting login, file operations, upload/download, offline downloads, and more.

[![Go Report Card](https://goreportcard.com/badge/github.com/SheltonZhu/115driver)](https://goreportcard.com/report/github.com/SheltonZhu/115driver)
[![Release](https://img.shields.io/github/release/SheltonZhu/115driver)](https://github.com/SheltonZhu/115driver/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/SheltonZhu/115driver/v4.svg)](https://pkg.go.dev/github.com/SheltonZhu/115driver)
[![Go Version](https://img.shields.io/badge/Go-1.23+-00ADD8?logo=go)](https://go.dev/)
[![License](https://img.shields.io/:License-MIT-orange.svg)](https://raw.githubusercontent.com/SheltonZhu/115driver/main/LICENSE)

## Table of Contents

- [Features](#features)
- [Installation](#installation)
- [Quick Start](#quick-start)
- [CLI](#cli)
- [MCP Server](#mcp-server)
- [API Reference](#api-reference)
- [Troubleshooting](#troubleshooting)
- [Project Structure](#project-structure)
- [Contributing](#contributing)
- [License](#license)

## Features

**Authentication** — Cookie-based login, QR code login, and user identity verification.

**File Operations** — List, rename, move, copy, delete, download, upload (with rapid upload via SHA1 deduplication and multipart upload via Aliyun OSS), search with filters, and get file info/statistics.

**Offline Downloads** — Add HTTP, ED2K, and magnet link download tasks; list, delete, and clear tasks.

**Share** — Create share links and download files via share code.

**Recycle Bin** — List, restore, and permanently delete items.

**CLI** — Full-featured command-line interface with colored table output, JSON mode for scripts, shell completions, and multiple profile support.

**MCP Server** — [Model Context Protocol](https://modelcontextprotocol.io/) server for AI application integration (Claude Desktop, Cursor, etc.).

## Installation

```bash
go get github.com/SheltonZhu/115driver
```

## Quick Start

### Basic Usage

```go
package main

import (
    "github.com/SheltonZhu/115driver/pkg/driver"
    "log"
)

func main() {
    // Option 1: Import credentials from cookie string
    cr, err := driver.CredentialFromCookie("your_cookie_string")
    if err != nil {
        log.Fatalf("Failed to create credential: %v", err)
    }

    // Option 2: Create credentials manually
    // cr := &driver.Credential{
    //     UID:  "your_uid",
    //     CID:  "your_cid",
    //     SEID: "your_seid",
    //     KID:  "your_kid",
    // }

    // Create client with credentials
    client := driver.Default().ImportCredential(cr)

    // Check login status
    if err := client.LoginCheck(); err != nil {
        log.Fatalf("Login failed: %v", err)
    }

    log.Println("Successfully logged in!")
}
```

### Common Operations

The examples below assume you have an authenticated `client` (see Basic Usage above).

```go
// Download a file using pickcode
downloadInfo, err := client.Download("pickcode_here")
if err != nil { /* handle error */ }
fileReader, _ := downloadInfo.Get()
defer fileReader.Close()
// write fileReader to file...
```

#### Empty User-Agent (UA-free CDN downloads)

115 CDN download links returned by `DownloadWithUA` may be bound to the
User-Agent used to fetch them, so tools that fetch the links without a UA
(e.g. mediainfo, openlist) require the request to carry **no** `User-Agent`
header at all (see [issue #80](https://github.com/SheltonZhu/115driver/issues/80)):

```go
// Fetch the download-URL request with no User-Agent header on the wire
info, err := client.DownloadWithUA(pickCode, "")
// info.Header["User-Agent"] is empty, matching what was actually sent
```

This is implemented client-wide in `applyEmptyUAHandling`
(`pkg/driver/client.go`) and is intentionally ad-hoc because resty provides
no option to omit its default `go-resty/<version>` User-Agent:

1. An explicitly empty UA (empty string, whitespace, or nil header value) is
   replaced with an internal sentinel before resty's middleware runs, so
   resty does not inject its default UA.
2. The sentinel is stripped from the wire request right before sending — the
   actual bytes carry no `User-Agent` header.
3. resty deep-copies request headers into the raw HTTP request, so its own
   `resp.Request.Header` keeps the sentinel internally; it is realigned to
   the actually-sent value after each response, and `DownloadInfo.Header`
   reads the raw sent request headers.

Notes:

- Do not re-add a UA to `DownloadInfo.Header` after the call, and do not
  "clean up" the returned header manually — both would mask the wire
  behavior.
- `SetHttpClient` and `WithRestyClient` replace the underlying resty client;
  the hooks are re-installed automatically, so empty-UA handling keeps
  working for every client configuration.

```go
// Upload a file (auto-selects rapid upload or multipart via OSS)
file, _ := os.Open("/path/to/local/file.zip")
defer file.Close()
fileInfo, _ := file.Stat()
uploadID, err := client.RapidUploadOrByOSS(
    "0",            // parent directory ID ("0" for root)
    fileInfo.Name(),
    fileInfo.Size(),
    file,
)
```

```go
// List files in root directory
files, err := client.List("0")
for _, f := range files {
    log.Printf("File: %s, Size: %d, Type: %s", f.Name, f.Size, f.Type)
}
```

```go
// Search for files
results, err := client.Search(&driver.SearchOption{
    SearchValue: "document",
    Limit:       100,
})
for _, r := range results.Files {
    log.Printf("File: %s, Size: %d", r.Name, r.Size)
}
```

```go
// Add offline download task
taskIDs, err := client.AddOfflineTaskURIs(
    []string{"https://example.com/file.zip"},
    "0", // "0" for root directory
)
```

## CLI

115driver includes a CLI tool for interacting with 115 cloud storage from the command line, designed for both human use (colored table output) and AI agent consumption (`--json` flag).

### Install

```bash
go install github.com/SheltonZhu/115driver/cmd/115driver@latest
```

### Authentication

```bash
# QR code login (interactive)
115driver login

# Cookie login
115driver login --cookie "UID=xxx;CID=xxx;SEID=xxx;KID=xxx"

# Verify identity
115driver whoami

# Account and storage info
115driver info
```

Credentials are stored in `~/.115driver/config.toml` and support multiple profiles.

### Authentication Priority

1. `--cookie` flag
2. `DRIVER115_COOKIE` environment variable
3. Config file (`~/.115driver/config.toml`)

Additional env vars: `DRIVER115_CONFIG` (config path), `DRIVER115_PROFILE` (profile name).

### Read-only share listing

`share list` inspects one directory page. It **never** logs in, uses saved
cookies, saves files to your drive, or downloads their contents. Only shares
that allow anonymous listing are supported. Supply a canonical HTTPS link
on `115.com` or `115cdn.com` with no query or fragment. Keep the optional
passcode out of the URL and command arguments. Example (Bash):

```bash
115driver share list https://115.com/s/CODE --json
(
  read -rs -p 'Share passcode: ' DRIVER115_SHARE_PASSWORD; echo >&2
  export DRIVER115_SHARE_PASSWORD
  115driver share list https://115.com/s/CODE --path 'Season 1/Extras' --limit 50 --json
)
```

The link itself is visible in shell history and process arguments. Treat
the share code as sensitive. The CLI rejects debug and account options,
does not follow redirects, and only sends the share request to
`https://webapi.115.com/share/snap`. Passcodes are alphanumeric (up to
32 characters). There is no automatic authenticated fallback.

Omit both selectors for the root (`"0"`). Use either `--dir-id` with a
decimal directory ID or `--path` with a relative, slash-separated path.
Path lookup checks all pages at each level for an exact, unique directory
name. For duplicate names, use the ID. No absolute paths or dot segments.

`--json` emits one standard CLI envelope. Example with `--limit 1`:

```json
{"success":true,"code":0,"data":{"dir_id":"0","offset":0,"limit":1,"total":2,"next_offset":1,"items":[{"file_id":"123","parent_id":"0","name":"Season 1","is_dir":true,"size":0}]}}
```

- Repeat the same link and credentials with `--dir-id 0 --offset 1` for the
  next page in this example. Use `--dir-id 123` to open the listed directory.
  The limit defaults to 20 (1–500). Offsets are zero-based. Follow
  `next_offset` until it is `null`, even after a short page.
- IDs are decimal strings. `parent_id` is the directory listed within the
  share, not the owner's private parent. File sizes are integer bytes
  (use a lossless integer decoder); absent directory sizes default to zero.
- Nonzero exit codes indicate failure; do not interpret an error as an
  empty listing. This envelope is not the legacy Python CLI's bare array.
- Errors distinguish network/DNS/TLS/timeouts, HTTP status, and a rejected
  share result. HTTP 401/403 does not establish that a passcode is wrong.
  The output does not include the original transport error, response body,
  redirect target, share link or passcode.

### Save selected share files (writes to your account)

`share save` submits one authenticated request for exactly the specified
files. Unlike `share list`, it **writes** to an existing directory in
your drive. Inspect the source and destination first. Supply
`DRIVER115_COOKIE` securely in the environment (UID, CID, SEID and optional
KID), and `DRIVER115_SHARE_PASSWORD` if required. Saved login profiles,
account flags and debug output are not used. Use the same canonical link
format as for `share list`.

```bash
# Example: one selected file in the share root and one in folder 70.
# Replace the link and every ID with the ones you reviewed before executing.
115driver share save https://115.com/s/CODE \
  --source-dir-id 0 --source-dir-id 70 \
  --file-id 21 --file-id 22 --to-dir-id 90 --json
```

- Use one `--file-id` per selected regular file, one `--source-dir-id` per
  distinct immediate parent (default: only the share root, 0), and one
  nonzero `--to-dir-id`. IDs must be unique within each group. There is no
  recursive transfer, destination creation or implicit root destination.
- Before submitting, the command checks the direct anonymous share listings,
  verifies the account at `my.115.com`, and checks the destination listing
  at `webapi.115.com`. Missing or ambiguous IDs, duplicate selected names,
  and existing destination names stop the transfer. These checks cannot
  prevent concurrent changes. Limits: 500 file IDs, 500 source IDs,
  20,000 total source entries and 20,000 destination entries.
- A successful POST to `https://webapi.115.com/share/receive` acknowledges
  submission only. IDs in the receipt are the **source IDs**, not the IDs
  of the saved copies. Check the destination separately before relying on
  completion. There is no automatic retry, fallback, or redirect.
- Exit 5 indicates invalid selection arguments, 2 missing or unverified
  credentials, 1 a failed preflight or explicit rejection, and 4 an
  **unknown submission outcome**. On a lost or ambiguous acknowledgement,
  check the destination before considering any manual retry.

```json
{"success":true,"code":0,"data":{"accepted":true,"file_ids":["21","22"],"to_dir_id":"90","completed":false,"verified":false}}
```

### Commands

```bash
# List files
115driver ls /path/to/dir
115driver ls -l /path/to/dir          # detailed view

# File info
115driver stat /path/to/file

# Account and storage info
115driver info

# Create directories
115driver mkdir /new/dir
115driver mkdir -p /deep/nested/dir   # create parents

# Move / Copy / Rename / Delete
115driver mv /source/file /dest/dir
115driver cp /source/file /dest/dir
115driver rename /path/to/file new_name
115driver rm /path/to/file
115driver rm /path/to/dir --force      # required for directory deletes in --json mode

# List directory contents
115driver ls /remote/dir --limit 100 --offset 0
# Text output prints a next-offset hint when a page may have more entries.
# With --json, ls includes offset, limit, has_more, and next_offset.

# Upload & Download
115driver upload /local/file /remote/dir
115driver download /remote/file /local/dir
115driver download /remote/file /local/dir --timeout 6h  # default 2h, 0 disables timeout

# Search
115driver search keyword
115driver search keyword -t video     # filter by type
115driver search keyword --sort size  # sort results

# Offline downloads (HTTP/ED2K/magnet)
115driver offline add <url>
115driver offline add <url> -d /save/dir
115driver offline list
115driver offline rm <hash>
```

### JSON Output

All commands support `--json` for machine-readable output:

```bash
115driver --json ls /path/to/dir
115driver --json stat /path/to/file
115driver --json info
```

For `ls --json` and `search --json`, file and directory entries include `parent_id` when the parent directory is known:

- For a file, `parent_id` identifies its containing directory; for a directory, it identifies that directory's parent.
- `parent_id: "0"` is the root-directory marker and is emitted as-is.
- A missing `parent_id` means the parent is unknown (for example, in some search results), not that the entry is in the root directory.

### Shell Completion

```bash
# Bash
echo 'source <(115driver completion bash)' >> ~/.bashrc

# Zsh
echo 'source <(115driver completion zsh)' >> ~/.zshrc

# Fish
115driver completion fish > ~/.config/fish/completions/115driver.fish
```

## MCP Server

115driver includes an MCP (Model Context Protocol) server for AI application integration (Claude Desktop, Cursor, etc.).

### Install

**Option 1: go install**

```bash
go install github.com/SheltonZhu/115driver/mcp@latest
```

**Option 2: build from source**

```bash
git clone https://github.com/SheltonZhu/115driver.git
cd 115driver
go build -o 115driver-mcp-server ./mcp/
```

### Usage

```bash
# If installed via go install:
mcp --cookie="UID=xxx;CID=xxx;SEID=xxx;KID=xxx"

# If built from source:
./115driver-mcp-server --cookie="UID=xxx;CID=xxx;SEID=xxx;KID=xxx"

# Allow longer MCP HTTP transfers:
./115driver-mcp-server --cookie="UID=xxx;CID=xxx;SEID=xxx;KID=xxx" --download-timeout=6h

# Optional MCP transfer size limits:
# download_file is unlimited by default; upload_from_url defaults to 2 GiB.
./115driver-mcp-server --cookie="UID=xxx;CID=xxx;SEID=xxx;KID=xxx" --download-max-bytes=0 --url-upload-max-bytes=10737418240

# Register tools that mutate 115 cloud state:
./115driver-mcp-server --cookie="UID=xxx;CID=xxx;SEID=xxx;KID=xxx" --allow-destructive-tools
```

By default, the MCP server only registers read-only cloud tools plus
`download_file`, which requires `--local-root` before it can write locally.
Local-root validation resolves existing target paths and existing parent
directories before allowing local reads or writes, so symlinks cannot point MCP
file tools outside the configured root.
Tools that create, upload, move, rename, delete, clean recycle bin items, or
add/remove offline tasks require `--allow-destructive-tools`.
`upload_from_url` only accepts HTTP/HTTPS URLs, rejects redirects to unsafe
hosts, and blocks loopback/private/link-local resolved addresses. If a hostname
resolves to multiple safe addresses, MCP HTTP transfers try later addresses when
an earlier address cannot be reached.

### Available Tools

| Category | Tools |
|----------|-------|
| **Account** | `getAccountInfo` |
| **Directory** | `listDirectory` |
| **File** | `stat`, `download_file`, `get_download_info`; with `--allow-destructive-tools`: `mkdir`, `delete`, `rename`, `move`, `copy`, `upload_from_url`, `upload_from_local` |
| **Search** | `search` |
| **Offline** | `listOfflineTasks`; with `--allow-destructive-tools`: `addOfflineTaskURIs`, `deleteOfflineTasks`, `clearOfflineTasks` |
| **Share** | `getShareSnap` |
| **Recycle** | `listRecycleBin`; with `--allow-destructive-tools`: `revertRecycleBin`, `cleanRecycleBin` |

### Configure with Claude Desktop

Add to your `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "115driver": {
      "command": "mcp",
      "args": ["--cookie=UID=xxx;CID=xxx;SEID=xxx;KID=xxx"]
    }
  }
}
```

## API Reference

For detailed API documentation, visit [pkg.go.dev](https://pkg.go.dev/github.com/SheltonZhu/115driver).

## Troubleshooting

### Login Issues

If you encounter login issues:
1. Make sure your cookie is valid and not expired
2. Check that all required fields (UID, CID, SEID, KID) are present
3. Try logging in through the web interface first to obtain a fresh cookie

### Upload/Download Issues

If upload or download fails:
1. Verify file paths are correct
2. Check your internet connection
3. Ensure you have sufficient storage space
4. Check the returned error message for specific details

### Rate Limiting

The 115 API may have rate limits. If you encounter rate limiting errors:
1. Add delays between operations
2. Implement retry logic with exponential backoff
3. Consider using a proxy if needed

## Project Structure

```
115driver/                    # Go 1.23+
├── cmd/
│   └── 115driver/            # CLI entry point (go install binary)
├── cli/                      # CLI implementation
│   ├── cmd/                  # Cobra commands
│   └── internal/             # Internal packages (auth, output, resolver)
├── internal/                 # Shared app-level helpers
├── pkg/
│   ├── driver/               # Core driver (client, login, file, upload, download, search, share, offline)
│   └── crypto/               # Cryptography utilities (ECDH, AES, RSA)
└── mcp/                      # MCP server (stdin/stdout JSON-RPC 2.0)
    ├── main.go               # Entry point
    └── server/tools/         # Tool implementations (account, dir, file, search, offline, share, recycle)
```

## Star History

[![Star History Chart](https://api.star-history.com/svg?repos=sheltonzhu/115driver&type=date&legend=top-left)](https://www.star-history.com/#sheltonzhu/115driver&type=date&legend=top-left)

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.

## Contributors

<!-- readme: contributors -start -->
<table>
<tr>
    <td align="center">
        <a href="https://github.com/SheltonZhu">
            <img src="https://avatars.githubusercontent.com/u/26734784?v=4" width="100;" alt="SheltonZhu"/>
            <br />
            <sub><b>SheltonZhu</b></sub>
        </a>
    </td>
    <td align="center">
        <a href="https://github.com/xhofe">
            <img src="https://avatars.githubusercontent.com/u/36558727?v=4" width="100;" alt="xhofe"/>
            <br />
            <sub><b>xhofe</b></sub>
        </a>
    </td>
    <td align="center">
        <a href="https://github.com/Ovear">
            <img src="https://avatars.githubusercontent.com/u/1362137?v=4" width="100;" alt="Ovear"/>
            <br />
            <sub><b>Ovear</b></sub>
        </a>
    </td>
    <td align="center">
        <a href="https://github.com/power721">
            <img src="https://avatars.githubusercontent.com/u/2384040?v=4" width="100;" alt="power721"/>
            <br />
            <sub><b>power721</b></sub>
        </a>
    </td></tr>
</table>
<!-- readme: contributors -end -->

## License

[MIT](LICENSE)
