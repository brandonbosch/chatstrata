# Redaction

chatstrata finds secrets and personal details in text and replaces them with
typed placeholders such as `[REDACTED:OPENAI_PROJECT_KEY]`. Detection is local
and deterministic: no network, no model downloads, the same answer every time.
The same rules guard two things: what leaves your machine, and what you keep.

```sh
chatstrata redact text 'mail alice@example.com from /home/alice/work on buildbox.local'
```

```
mail [REDACTED:EMAIL] from /home/[REDACTED:USERNAME]/work on [REDACTED:HOSTNAME]
```

Add `--json` to see which rule matched where. Findings carry rule IDs and byte
offsets, never the matched text.

## The egress gate

Before [labeling](labeling.md) sends anything, the gate checks the request:

1. Projects outside `--project`, or listed in `--exclude-project`, are dropped.
2. Every string field is redacted with your policy.
3. If a field is over the size cap, the policy is invalid or the engine errors,
   the run stops. The original text is never sent instead.

`label run --dry-run --show-state` prints the redacted request so you can read
exactly what would go out.

## What it catches

**Secrets.** More than 80 rules cover provider API keys (OpenAI, Anthropic,
OpenRouter, Mistral, Groq, xAI and more), cloud credentials, GitHub, GitLab,
Slack, Stripe and other service tokens, JWTs, private keys, credentials in
URLs, bearer headers, and `PASSWORD=`-style assignments. `chatstrata redact rules`
lists every rule in your policy.

**Personal details.**

- email addresses
- IPv4 and IPv6 addresses, except loopback and unspecified ones. A short IPv6
  match inside an identifier, such as `created_at::date`, is left alone
- the user segment of home paths (`/home/<user>`, `/Users/<user>`,
  `C:\Users\<user>`), so the path keeps its shape
- your OS username, plus any usernames you configure
- private hostnames ending in `.local`, `.internal`, `.lan`, `.home` or
  `.corp`, plus any you configure

Names, street addresses, medical details and free-form locations aren't
inferred. Add them with a [word list](#your-own-rules).

**Profiles.** `balanced` is the default. `fast` runs fewer rules, and `deep` runs
more, preferring a false positive to a miss. Set one
in the policy file, or pass `--profile` to any `redact` or `label run` command.

## Your own rules

The policy lives at `~/.config/chatstrata/redaction.toml` (or
`$XDG_CONFIG_HOME/chatstrata/redaction.toml`). Point
`$CHATSTRATA_REDACTION_CONFIG` or `--config` somewhere else to use another one.
Without a file you get the built-in policy. Unknown keys are rejected, so a
typo can't quietly weaken it.

```toml
[redaction]
profile = "balanced"           # fast, balanced or deep
collect = false                # true: redact new turns before they are logged
usernames = ["alice"]          # in addition to your OS username
private_hosts = ["buildbox"]   # in addition to the suffixes above

[[redaction.rules]]
id = "acme-token"
pattern = '''ACME_KEY=([A-Za-z0-9]{20,})'''
secret_group = 1               # replace only the captured value
category = "ACME_KEY"          # → [REDACTED:ACME_KEY]
entropy = 2.0                  # skip low-entropy matches like ACME_KEY=aaaa…
allowlist = ["EXAMPLE"]        # substrings that suppress a match
projects = ["acme"]            # optional: only in these projects

[[redaction.dictionaries]]
id = "people"
terms = ["Alice Example", "Acme Corp"]
category = "PERSON"
```

Patterns are Go RE2 (no lookaround). Dictionaries match whole words, ignoring
case for ASCII terms. Test a rule before you rely on it:

```sh
chatstrata redact text --project acme 'export ACME_KEY=Zq81mXv0Lr4tYw9Bn2Kc'
```

Changing the policy changes its `redaction_version`. Each label run records
the version it was redacted with, so you can tell them apart.

## Redacting the archive

Three options, from lightest to most thorough:

```sh
chatstrata redact scan                  # audit: count matches by rule, change nothing
chatstrata redact apply                 # redact what agents and queries see
chatstrata redact purge --hard --yes    # rewrite this device's log itself
```

**`apply`** scans message text, tool payloads, raw events and titles, then
redacts them in the database. The run is kept in `chatstrata-go.redactions/`
and replayed after every collection and `rebuild`, so redacted text stays
redacted. The `redaction_runs` and `redactions` tables let you audit it with
SQL. The plaintext is still in the observation log.

**`purge --hard`** rewrites this device's log so the plaintext is gone from it,
then rebuilds. It keeps the old log as `chatstrata-go.log.purged-<time>`, which
still holds the plaintext. Delete it once you've checked the result, or pass
`--delete-old`. Purge refuses an archive that syncs with other devices, because
it can't reach their copies or the relay.

**Collection-time redaction.** With `collect = true` in the policy, new turns
are redacted before they're written to the log, so their plaintext never
lands. This affects only new turns; use `apply` or `purge` for what's already
there. Every device that shares a sync space must use the same policy.

## Limits

Redaction can't reach copies on other devices, on the relay, in backups or in
the original tool's transcripts. On modern storage it is not secure deletion.

A key that reached a transcript has been disclosed. Rotate it.
