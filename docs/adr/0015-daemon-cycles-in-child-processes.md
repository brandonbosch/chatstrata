# ADR 0015: Run daemon cycles in child processes

**Status:** Accepted
**Date:** 2026-12-30
**Amends:** [0011](0011-raw-events-opt-in-and-deferred-fts.md) (a fatal DuckDB error no longer ends the daemon)

## Context

The daemon works for a few seconds every five minutes, but it kept the memory
of its last run in between. On three devices with the same archive it held
435-465 MB while idle, after closing DuckDB. Go's heap was about 4 MB of that.
Nearly all the rest was native memory that had been allocated and not returned
to the system. `--memory-limit` doesn't control it, and restarting the daemon
helped only until the next run that saved something.

## Decision

1. `chatstrata daemon` starts `chatstrata daemon --once` for each run, with the
   same options, and waits for it to exit before starting the interval. It
   never opens the archive itself.
2. A failed run is logged with its reason and the daemon carries on. ADR 0011
   had the daemon exit on a fatal DuckDB error to get a clean process; every
   run now has one.
3. On SIGTERM or interrupt the daemon asks the running child to stop and kills
   it after 15 seconds. After SIGTERM it then ends by that signal, as before,
   so launchd and systemd restart rules don't change.

## Consequences

- Memory used by a run is released when it ends, whichever library allocated
  it. The peak during a run is unchanged.
- Each run pays for starting a process, which is small next to opening the
  archive.
- The binary is looked up on every run, so an upgraded binary is used from the
  next run. Restarting the daemon is still needed to upgrade the timer.
- If the daemon is killed outright (SIGKILL) while running in the foreground,
  a run in progress finishes on its own and exits.
- `--pprof` serves profiles only while a run is in progress.
- Nothing here depends on DuckDB, so it stays if the engine changes (#65).
