package main

import (
	"context"
	"errors"
	"runtime"
	"time"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/printsvc"
	"github.com/rangka-os/rangka-edge/internal/queue"
	"github.com/rangka-os/rangka-edge/internal/refdata"
	"github.com/rangka-os/rangka-edge/internal/runner"
)

// heartbeatEvery is how often `run` and `serve` report the device's status (contract 0058 §11, rangka-edge#8).
const heartbeatEvery = time.Minute

// beat builds one heartbeat from the queue, the runner, the reference data copy and the printers.
func beat(q *queue.Queue, r *runner.Runner, ref *refdata.Store, printers func() []edgesync.PrinterStatus) edgesync.Heartbeat {
	s := q.Stats()
	hb := edgesync.Heartbeat{Version: "rangka-edge " + Version, Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Queue: edgesync.HeartbeatQueue{Pending: s.Pending, Rejected: s.Dead}, Printers: []edgesync.PrinterStatus{}}
	if !s.OldestPendingAt.IsZero() {
		t := s.OldestPendingAt.UTC()
		hb.Queue.OldestPendingAt = &t
	}
	if t := r.LastPushAt(); !t.IsZero() {
		hb.LastPush = &t
	}
	if ref != nil {
		if st, err := ref.State(); err == nil && !st.PulledAt.IsZero() {
			t := st.PulledAt.UTC()
			hb.LastPull = &t
		}
	}
	if printers != nil {
		hb.Printers = printers()
	}
	return hb
}

// heartbeatLoop sends a heartbeat at once and then every heartbeatEvery until ctx ends; a failure waits for the next
// beat (it is status only), a revoked device stops it.
func heartbeatLoop(ctx context.Context, c *edgesync.Client, build func() edgesync.Heartbeat, logf func(string, ...any)) {
	t := time.NewTicker(heartbeatEvery)
	defer t.Stop()
	for {
		hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		_, err := c.Heartbeat(hctx, build())
		cancel()
		if errors.Is(err, edgesync.ErrRevoked) {
			logf("heartbeat: device revoked, stopped: %v", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// printerStatuses is the heartbeat's printers list (at most 8 reach the kernel, contract 0058 §11).
func printerStatuses(svc *printsvc.Service) []edgesync.PrinterStatus {
	out := []edgesync.PrinterStatus{}
	for _, h := range svc.Health() {
		out = append(out, edgesync.PrinterStatus{Name: h.Name, Status: h.Status, Error: h.Error, Paper: h.Paper, Cover: h.Cover,
			Online: h.Online, CheckedAt: h.CheckedAt})
	}
	return out
}
