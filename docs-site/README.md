# chatstrata documentation

Go application guides, published to GitHub Pages and served with the installer
at `https://chatstrata.sprawlcommons.com/` using Cloudflare static assets.
Zensical is optional documentation tooling; the application and tests are Go-only.

From the repository root:

```sh
sh scripts/build-site.sh
npx wrangler@4.156.0 deploy --config docs-site/wrangler.jsonc --dry-run
npx wrangler@4.156.0 deploy --config docs-site/wrangler.jsonc
```

Use a Wrangler installation logged into the domain's Cloudflare account.
The checked-in configuration publishes only `site/`, uses the ChatStrata
subdomain, and disables usage metrics and dependency instrumentation. It does
not publish archives, source transcripts, repository credentials, or an MCP
server. Never commit OAuth credentials or personal API tokens.

The shared logo is `docs-site/docs/images/chatstrata.svg`, used by the README,
documentation header/favicon, and landing-page favicon and static fallback.
Edit that file to update the mark everywhere.

Preview the combined build with `python3 -m http.server 8000 --directory docs-site/site`
from the repository root.

The build overlays the standalone landing page in `../site/` on the generated
documentation. Guides keep their existing paths (`/getting-started/`, `/mcp/`,
and so on). The landing page uses local assets only: one 2D canvas script
(`strata.mjs`) and the bundled OFL-licensed font. Each section arranges the same
field of word-sized dashes into its own form. It respects reduced motion,
provides a pause control, and stores nothing.

The documentation workflow builds and checks the same installer copy before
uploading its GitHub Pages artifact. Cloudflare deployment is separate unless
a scoped CI token/Workers build integration is configured.

The guides share the landing page's look through
`docs/stylesheets/extra.css`: dark only, no panels, the landing page's palette
and the `≡` mark. Its font is the landing page's `mono.ttf` at the site root,
so a plain `zensical serve` shows the system monospace instead. Because the
landing page replaces `/`, the docs' own front page is `overview.md`
(`/overview/`).
