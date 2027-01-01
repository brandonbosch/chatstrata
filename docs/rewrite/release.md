# Releasing chatstrata

Go releases use `v2.*` tags and module path
`github.com/brandonbosch/chatstrata/v2`. The Python application is preserved at
`python-final`; its publishing workflow has been retired. Existing PyPI
releases remain available, but the installer installs native Go binaries.

## Verify and tag

From the reviewed commit on `main`:

```sh
./scripts/check.sh --full
git tag v2.2.0
git push origin v2.2.0
```

The binary is pure Go (`CGO_ENABLED=0`), so one job cross-compiles every target.
A job per target then runs the tests natively and smoke-tests the packaged
binary before anything is published:

| Target | Tested on |
|---|---|
| linux/amd64 | ubuntu-latest |
| linux/arm64 | ubuntu-24.04-arm |
| darwin/amd64 | macos-15-intel |
| darwin/arm64 | macos-latest |

The Linux binaries are statically linked and need no particular libc. Windows
is not published: nothing runs its tests. `check.sh --full` keeps it compiling.

The smoke script runs in an empty home directory: `ingest --auto` twice, `mcp
config codex`, a query before and after `rebuild`, `reindex`, search, and the
stdio MCP binary through `internal/tools/smokemcp` (tool and schema discovery, a
count query, a rejected write and a rejected file read).

The workflow uploads `chatstrata_<version>_<os>_<arch>.tar.gz` and
`checksums.txt`. Tags with a suffix are prereleases; stable tags become the
latest release. `workflow_dispatch` can rebuild an existing tag and replace its
assets.

## Verify installation from the published assets

```sh
curl -fsSL https://chatstrata.sprawlcommons.com/install.sh | sh
chatstrata version
chatstrata ingest --auto
chatstrata mcp config codex
```

For an isolated download check, set `CHATSTRATA_INSTALL_DIR` to a temporary
directory and `CHATSTRATA_VERSION` to the exact tag. Do not replace a real
installation merely to test a candidate.

The installer prefers stable v2 releases even if a newer candidate exists.
Before the first stable release it can select a candidate. The override pins
an explicit tag. It verifies SHA-256, runs the binary's `version` command to
check compatibility before replacement, then installs to `~/.local/bin` (or
`CHATSTRATA_INSTALL_DIR`). It replaces a Python entry-point symlink without
writing through it. Restart an installed daemon with `schedule install` after
an upgrade; reconnect MCP clients so their server processes use the new binary.

`go test ./scripts` runs the real installer against local fake downloads,
covering stable/candidate selection, checksum rejection, symlink replacement,
and preservation of a working install when a new binary cannot run.

The independent installer fallback is:

```sh
curl -fsSL https://raw.githubusercontent.com/brandonbosch/chatstrata/main/scripts/install.sh | sh
```

## Publish docs and the domain installer

The documentation workflow builds Go-focused guides with optional Zensical
and copies `scripts/install.sh` byte-for-byte to the static site's root.
GitHub Pages remains available at the repository's Pages URL.

The public domain uses the same static artifact with Cloudflare Workers
Static Assets. Follow `docs-site/README.md` to build, dry-run, and deploy it.
`docs-site/wrangler.jsonc` configures only `chatstrata.sprawlcommons.com`;
the parent Sprawl Commons site is independent. Verify HTTPS, the HTML home
page, and `/install.sh` (text/plain, byte-identical to the repository script),
then run an isolated install from that exact public URL.

No MCP server, private transcripts, archives, or credentials belong on the
public site. Automatic Cloudflare deployment requires its own scoped CI token
or repository build integration; do not copy a personal OAuth login into CI.
