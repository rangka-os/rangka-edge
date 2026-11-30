package main

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"sort"
	"syscall"
	"time"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/refdata"
)

// defaultPullInterval is used until the kernel's config names one (sync.pull_interval_s).
const defaultPullInterval = 60 * time.Second

// pull fetches the device's config and reference data once (rangka-edge#7).
func (c *cli) pull() func([]string) int {
	return func([]string) int {
		dir, err := dataDir(*c.dirFlag)
		if err != nil {
			return c.fail("%v", err)
		}
		d, err := loadDevice(dir)
		if err != nil {
			return c.fail("%v", err)
		}
		st, err := refdata.Open(dir)
		if err != nil {
			return c.fail("%v", err)
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		rep, err := st.Pull(ctx, &edgesync.Client{BaseURL: d.Kernel, Token: d.Token})
		if err != nil {
			return c.fail("pull: %v (the last complete copy is kept)", err)
		}
		names := make([]string, 0, len(rep.Sets))
		for n := range rep.Sets {
			names = append(names, n)
		}
		sort.Strings(names)
		changed := "unchanged"
		if rep.ConfigChanged {
			changed = "changed"
		}
		fmt.Fprintf(c.stdout, "config %s\n", changed)
		for _, n := range names {
			fmt.Fprintf(c.stdout, "%s: %d rows\n", n, rep.Sets[n])
		}
		return 0
	}
}

// pullLoop pulls at once and then every pull interval until ctx ends. A failed pull is tried again after the
// sync backoff (2 s doubling to the interval), never faster; a revoked device stops it.
func pullLoop(ctx context.Context, st *refdata.Store, src refdata.Source, logf func(string, ...any)) {
	wait := time.Duration(0)
	failWait := 2 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		interval := defaultPullInterval
		if s, err := st.State(); err == nil && s.PullIntervalS > 0 {
			interval = time.Duration(s.PullIntervalS) * time.Second
		}
		_, err := st.Pull(ctx, src)
		switch {
		case err == nil:
			wait, failWait = interval, 2*time.Second
		case errors.Is(err, edgesync.ErrRevoked):
			logf("reference data: device revoked, pulling stopped: %v", err)
			return
		case ctx.Err() != nil:
			return
		default:
			logf("reference data pull failed, keeping the last complete copy: %v", err)
			wait = min(failWait, interval)
			failWait = min(failWait*2, interval)
		}
	}
}

// startPull opens the reference data store and pulls in the background until ctx ends.
func startPull(ctx context.Context, dir string, d device, logf func(string, ...any)) (*refdata.Store, error) {
	st, err := refdata.Open(dir)
	if err != nil {
		return nil, err
	}
	go pullLoop(ctx, st, &edgesync.Client{BaseURL: d.Kernel, Token: d.Token}, logf)
	return st, nil
}
