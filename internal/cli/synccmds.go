package cli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/devsync"
	"github.com/brandonbosch/chatstrata/v2/internal/relay"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func runRelay(e *env, args []string) error {
	fs := newFlagSet(e, "relay", "relay [--listen ADDR] [--data DIR]")
	listen := fs.String("listen", "127.0.0.1:8787", "Address to listen on. Keep it on localhost and put HTTPS in front (e.g. `tailscale serve`).")
	data := fs.String("data", "", "Where to keep segments (default: <data dir>/relay).")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	dir := *data
	if dir == "" {
		db, err := store.DefaultPath()
		if err != nil {
			return err
		}
		dir = filepath.Join(filepath.Dir(db), "relay")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           (&relay.Server{Dir: dir, Log: log.New(e.stdout, "relay ", log.LstdFlags)}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-e.ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	_, _ = fmt.Fprintf(e.stdout, "chatstrata relay listening on http://%s, storing in %s\n", *listen, dir)
	_, _ = fmt.Fprintln(e.stdout, "Expose it on your tailnet with HTTPS, e.g.: tailscale serve --bg http://"+*listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runPair(e *env, args []string) error {
	fs := newFlagSet(e, "pair", "pair [--relay URL] [--db PATH]")
	relayURL := fs.String("relay", "", "The relay's URL (required the first time).")
	db := fs.String("db", "", "Override the database path.")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	a, err := openArchive(e, *db)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()

	space, err := devsync.Load(a.log.Root, a.log.Identity.Space)
	switch {
	case err == nil:
		if *relayURL != "" {
			if space.Relay, err = devsync.ValidateRelay(*relayURL); err != nil {
				return usageError{err.Error()}
			}
		}
	case errors.Is(err, devsync.ErrNotPaired):
		if *relayURL == "" {
			return usageError{"pass --relay URL the first time, e.g. --relay https://relay.your-tailnet.ts.net"}
		}
		r, err := devsync.ValidateRelay(*relayURL)
		if err != nil {
			return usageError{err.Error()}
		}
		key, err := devsync.NewKey()
		if err != nil {
			return err
		}
		space = &devsync.Space{ID: a.log.Identity.Space, Key: key, Relay: r}
	default:
		return err
	}
	if err := devsync.Save(a.log.Root, space); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(e.stdout, "This device syncs through %s.\n\n", space.Relay)
	_, _ = fmt.Fprintln(e.stdout, "To add another device, run this there. The code contains the space key:")
	_, _ = fmt.Fprintln(e.stdout, "anyone who has it can read this archive, so share it only with yourself.")
	_, _ = fmt.Fprintln(e.stdout)
	_, _ = fmt.Fprintf(e.stdout, "  chatstrata join %s\n", space.PairingCode())
	return nil
}

func runJoin(e *env, args []string) error {
	fs := newFlagSet(e, "join", "join CODE [--db PATH]")
	db := fs.String("db", "", "Override the database path.")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usageError{"expected the code printed by `chatstrata pair`"}
	}
	space, err := devsync.ParsePairingCode(positional[0])
	if err != nil {
		return usageError{err.Error()}
	}
	a, err := openArchive(e, *db)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()

	if existing, err := devsync.Load(a.log.Root, a.log.Identity.Space); err == nil && existing.ID != space.ID {
		return errors.New("this device already belongs to another space; it can only be in one")
	}
	if err := a.log.AdoptSpace(space.ID); err != nil {
		return err
	}
	if err := devsync.Save(a.log.Root, space); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(e.stdout, "Joined. This device (%s) now syncs through %s.\n", short(a.log.Identity.Device), space.Relay)
	return syncNow(e, a, space, false)
}

func runSync(e *env, args []string) error {
	fs := newFlagSet(e, "sync", "sync [--set-relay URL] [--reseed] [--db PATH]")
	relayURL := fs.String("set-relay", "", "Change an already paired device's relay without displaying its space key, then sync.")
	reseed := fs.Bool("reseed", false, "Upload all locally held devices' segments, including offline devices, to seed a replacement relay.")
	db := fs.String("db", "", "Override the database path.")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	if *relayURL != "" {
		var err error
		*relayURL, err = devsync.ValidateRelay(*relayURL)
		if err != nil {
			return usageError{err.Error()}
		}
	}
	a, err := openArchive(e, *db)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()
	space, err := devsync.Load(a.log.Root, a.log.Identity.Space)
	if err != nil {
		return err
	}
	if *relayURL != "" {
		space.Relay = *relayURL
		if err := devsync.Save(a.log.Root, space); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(e.stdout, "This device now syncs through %s.\n", space.Relay)
	}
	return syncNow(e, a, space, *reseed)
}

// syncNow exchanges segments with the relay and applies what arrived.
func syncNow(e *env, a *archive, space *devsync.Space, reseed bool) error {
	sync := devsync.NewClient(space).Sync
	if reseed {
		sync = devsync.NewClient(space).Reseed
	}
	res, err := sync(e.ctx, a.log)
	recordSync(e, a.log.Root, err)
	if err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	stats, err := a.proj.CatchUp(e.ctx, false, e.stderr)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(e.stdout, "Synced. Uploaded: %d segments  Downloaded: %d segments  Conversations updated: %d\n",
		res.Uploaded, res.Downloaded, stats.Stored+stats.Removed)
	return nil
}

func runDevices(e *env, args []string) error {
	fs := newFlagSet(e, "devices", "devices [--db PATH]")
	db := fs.String("db", "", "Override the database path.")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	a, err := openArchive(e, *db)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()

	self := a.log.Identity.Device
	_, _ = fmt.Fprintf(e.stdout, "This device: %s\nSpace:       %s\n", self, a.log.Identity.Space)
	space, err := devsync.Load(a.log.Root, a.log.Identity.Space)
	if err == nil {
		_, _ = fmt.Fprintf(e.stdout, "Relay:       %s\n", space.Relay)
		printLastSync(e, a.log.Root)
	} else {
		_, _ = fmt.Fprintln(e.stdout, "Relay:       not set up (see `chatstrata pair`)")
	}

	local, err := a.log.Devices()
	if err != nil {
		return err
	}
	rows := map[string][2]string{self: {"0", "-"}}
	for _, d := range local {
		segs, err := a.log.Segments(d)
		if err != nil {
			return err
		}
		rows[d] = [2]string{fmt.Sprint(len(segs)), "-"}
	}
	if space != nil {
		remote, err := devsync.NewClient(space).Devices(e.ctx)
		if err != nil {
			_, _ = fmt.Fprintf(e.stdout, "\n(relay not reachable: %s)\n", err)
		}
		for _, d := range remote {
			r := rows[d.Device]
			if r[0] == "" {
				r[0] = "0"
			}
			r[1] = fmt.Sprint(d.Segments)
			rows[d.Device] = r
		}
	}
	ids := make([]string, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	_, _ = fmt.Fprintf(e.stdout, "\n  %-34s %10s %10s\n", "device", "local", "on relay")
	for _, id := range ids {
		mark := ""
		if id == self {
			mark = "  (this device)"
		}
		_, _ = fmt.Fprintf(e.stdout, "  %-34s %10s %10s%s\n", id, rows[id][0], rows[id][1], mark)
	}
	return nil
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
