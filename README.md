# 115driver

A comprehensive Go library, CLI tool, and MCP server for [115 cloud storage](https://115.com). It provides a full-featured driver for 115.com's API, supporting login, file operations, upload/download, offline downloads, and more.

[![Go Report Card](https://goreportcard.com/badge/github.com/holll/115driver)](https://goreportcard.com/report/github.com/holll/115driver)
[![Release](https://img.shields.io/github/release/holll/115driver)](https://github.com/holll/115driver/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/holll/115driver.svg)](https://pkg.go.dev/github.com/holll/115driver)
[![Go Version](https://img.shields.io/badge/Go-1.23+-00ADD8?logo=go)](https://go.dev/)
[![License](https://img.shields.io/:License-MIT-orange.svg)](https://raw.githubusercontent.com/holll/115driver/main/LICENSE)

> This fork of [SheltonZhu/115driver](https://github.com/SheltonZhu/115driver) publishes an independent Go module starting at **v1.4.0**. Import `github.com/holll/115driver/pkg/driver` throughout your application. Older tags use the upstream module path. Existing CLI commands are unchanged.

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

**File Operations** — List, rename, move, copy, delete, download, upload (with rapid upload via SHA1 deduplication and multipart upload via Aliyun OSS), recursive folder upload, search with filters, and get file info/statistics.

**Offline Downloads** — Add HTTP, ED2K, and magnet link download tasks; list, delete, and clear tasks.

**Share** — Create share links and download files via share code.

**Recycle Bin** — List, restore, and permanently delete items.

**CLI** — Full-featured command-line interface with colored table output, JSON mode for scripts, shell completions, and multiple profile support.

**MCP Server** — [Model Context Protocol](https://modelcontextprotocol.io/) server for AI application integration (Claude Desktop, Cursor, etc.).

## Installation

```bash
go get github.com/holll/115driver/pkg/driver@v1.4.0
```

## Quick Start

### Basic Usage

```go
package main

import (
    "github.com/holll/115driver/pkg/driver"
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
go install github.com/holll/115driver/cmd/115driver@latest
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

### Proxy and SDK transfers

```bash
# Build this checkout or use a v1.4.0+ release.
go build -o 115driver ./cmd/115driver
DRIVER115_PROXY=http://127.0.0.1:7890 ./115driver ls /
DRIVER115_PROXY=direct ./115driver info
```

Set `DRIVER115_PROXY` to `http://`, `https://`, `socks5://` or `socks5h://` plus a host and port (optional URL-encoded user info); `direct` ignores environment proxies. Unset preserves system defaults. This applies to both login methods, API requests, downloads and OSS uploads. Invalid configuration fails closed. Use only trusted proxies and keep credentials out of logs and shell history.

Go SDK: `driver.WithClient(&http.Client{Transport: rt})` shares transport with QR, API, CDN and HTTPS OSS requests without sharing the API cookie jar with OSS. `driver.ProxyTransport(raw)` validates proxy settings. `DownloadWithUA` returns a temporary URL and headers; `info.HTTPClient()` provides its transport with a separate transfer timeout. Never log these links or forward account cookies to a CDN. For an operation-scoped upload client use `driver.WithUpload(ctx, func(n int64) { ... })` to receive cumulative payload bytes, excluding digest reads and duplicate bytes on part retries. Rapid uploads may finish without a body transfer. Do not treat transmitted bytes as confirmation of remote success.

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
115driver upload /local/folder /remote/dir     # recursively uploads a directory tree
115driver upload /dir/*.mp4 /remote/dir        # uploads multiple sources (files and/or folders)
115driver download /remote/file /local/dir
115driver download /remote/file /local/dir --timeout 6h  # default 2h per file, 0 disables timeout
115driver download /remote/folder /local/folder         # 递归下载，/local/folder 是目标根目录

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

For folder uploads, the JSON result includes `folders_created`, `files_uploaded`
and `files_skipped`; when some files failed, the envelope carries
`success:false` with an `errors` list and a non-zero exit code while still
including the partial counts.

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
go install github.com/holll/115driver/mcp@latest
```

**Option 2: build from source**

```bash
git clone https://github.com/holll/115driver.git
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
| **File** | `stat`, `download_file`, `get_download_info`; with `--allow-destructive-tools`: `mkdir`, `delete`, `rename`, `move`, `copy`, `upload_from_url`, `upload_from_local` (file or directory) |
| **Search** | `search` |
| **Offline** | `listOfflineTasks`; with `--allow-destructive-tools`: `addOfflineTaskURIs`, `deleteOfflineTasks`, `clearOfflineTasks` |
| **Share** | `getShareSnap` |
| **Recycle** | `listRecycleBin`; with `--allow-destructive-tools`: `revertRecycleBin`, `cleanRecycleBin` |

`upload_from_local` accepts either a file or a directory: passing a directory
recursively uploads the whole tree, creating a matching remote folder for each
local subdirectory. The remote root folder is named after the source directory
(or overridden with `file_name`); symlinks are skipped. Partial failures are
reported in the result's `errors` list with `files_uploaded`/`folders_created`
counts while the remaining files are still uploaded.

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

For detailed API documentation, visit [pkg.go.dev](https://pkg.go.dev/github.com/holll/115driver).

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
