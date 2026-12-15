// Command rangka-edge is the Rangka agent that runs at the outlet: it executes device connectors
// (printer, barcode scanner, cash drawer, RFID), keeps a local queue while offline and syncs with the
// Rangka kernel. See rangka-os/docs/contracts/0003-edge-and-devices.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/edgesync/kernelstub"
	"github.com/rangka-os/rangka-edge/internal/queue"
	"github.com/rangka-os/rangka-edge/internal/refdata"
	"github.com/rangka-os/rangka-edge/internal/runner"
	"github.com/rangka-os/rangka-edge/internal/update"
)

// Version is set at build time with -ldflags "-X main.Version=…".
var Version = "0.0.0-dev"

const usageText = `rangka-edge: Rangka agent for the outlet

Usage:
  rangka-edge register --kernel <url> --code <pairing-code> [--name <name>] [--force]
  rangka-edge enqueue --kind <kind> [--key <key>] [--actor <a>] [--occurred-at <RFC3339>] --payload <json|->
  rangka-edge status [--json]
  rangka-edge flush                 push the queue once
  rangka-edge run [--update-url <url>]
                                    push the queue and pull reference data until stopped (SIGINT, SIGTERM)
  rangka-edge pull                  pull the device config and reference data once
  rangka-edge dev-kernel [--addr 127.0.0.1:8787] --code <code>   stub kernel for manual tests
  rangka-edge print [--printer tcp://host:9100|file:/path] [--layout receipt|kitchen] [--cols 48|32]
                    [--station <name>] [--outlet-name <name>] [--copy] [--drawer] [--job <id>] [--preview] <job.json|->
                                    print a pos_sale as a receipt or kitchen ticket (ESC/POS)
  rangka-edge print-test [--printer tcp://host:9100|file:/path] [--cols 48|32] [--logo <png>] [--code-page pc858]
                    [--qr <payload>] [--preview]
                                    print a test page: logo, code page and the same QRIS as a native QR and an image
  rangka-edge printer-sim [--listen 127.0.0.1:9100] [--out <dir>] [--once] [--paper ok|near_end|out] [--cover-open]
                    [--error] [--silent]
                                    network printer simulator; answers DLE EOT status (stdin: paper out, cover open ...)
  rangka-edge printer-status [--printer tcp://host:9100|file:/dev/...] [--json]
                                    ask a printer for its real-time status (paper, cover, errors)
  rangka-edge serve [--listen 127.0.0.1:9180] [--printer name=tcp://host:9100 ...] [--route receipt|kitchen=name ...]
                    [--origin https://<site> ...] [--cols 48|32] [--device name=scanner|scale:<address> ...]
                    [--update-url <url>]
                                    local print and device endpoint for the cashier screen, plus sync (contract 0045 draft)
  rangka-edge devices [list|ports|watch|read <name>] [--device name=scanner|scale:<address>[,protocol=..] ...]
                                    scanners and scales of <dir>/devices.json: list them, the ports found, watch reads,
                                    or read one weight or scan
  rangka-edge device-sim [--driver scale|scanner] [--protocol ascii|mt-sics|toledo|nci] [--listen 127.0.0.1:9200]
                                    scale or scanner simulator on TCP (stdin: a weight in kg, or a code)
  rangka-edge update [status|check|apply|rollback] [--manifest <url|file>] [--json]
                                    signed self-update: show the state, look for a release, install it, or go back
  rangka-edge service install|uninstall|start|stop|status [--name rangka-edge] [--no-start] [-- <serve flags>]
                                    Windows: run serve as a service that starts with the PC and restarts on failure
                                    (run as Administrator; the data directory is passed to the service as --dir)
  rangka-edge version

Every command except version, help and device-sim takes --dir <path>
(default: $RANGKA_EDGE_DIR, else the user config dir + /rangka-edge).
`

func main() {
	// started by the Windows service manager: serve until it says stop (a self-update restarts through it)
	if code, ok := runAsService(os.Args[1:]); ok {
		os.Exit(code)
	}
	code := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	// self-update: a new version was installed, or a failed one rolled back; start the binary in place again
	if exe := takeRestart(); exe != "" {
		if err := update.Restart(exe, os.Args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "rangka-edge: restart after update: %v\n", err)
			os.Exit(1)
		}
	}
	os.Exit(code)
}

// run executes one command and returns the exit code: 0 ok, 1 runtime error, 2 usage error.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version":
		fmt.Fprintln(stdout, Version)
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return 0
	case "register", "enqueue", "status", "flush", "run", "pull", "dev-kernel", "print", "print-test", "printer-sim", "printer-status", "serve",
		"devices", "device-sim", "update", "service":
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usageText)
		return 2
	}

	fs := flag.NewFlagSet("rangka-edge "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dirFlag := fs.String("dir", "", "data directory")
	c := &cli{stdin: stdin, stdout: stdout, stderr: stderr, fs: fs, dirFlag: dirFlag}
	var do func(rest []string) int
	switch cmd {
	case "register":
		do = c.register()
	case "enqueue":
		do = c.enqueue()
	case "status":
		do = c.status()
	case "flush":
		do = c.flush()
	case "run":
		do = c.withUpdate(c.run())
	case "pull":
		do = c.pull()
	case "dev-kernel":
		do = c.devKernel()
	case "print":
		do = c.print()
	case "print-test":
		do = c.printTest()
	case "printer-sim":
		do = c.printerSim()
	case "printer-status":
		do = c.printerStatus()
	case "serve":
		do = c.withUpdate(c.serve())
	case "devices":
		do = c.devicesCmd()
	case "device-sim":
		do = c.deviceSim()
	case "update":
		do = c.updateCmd()
	case "service":
		do = c.serviceCmd()
	}
	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	return do(fs.Args())
}

type cli struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	fs             *flag.FlagSet
	dirFlag        *string
	exe            string // the running binary, set by withUpdate for serve and run
}

func (c *cli) fail(format string, a ...any) int {
	fmt.Fprintf(c.stderr, "rangka-edge %s: %s\n", c.fs.Name()[len("rangka-edge "):], fmt.Sprintf(format, a...))
	return 1
}

func (c *cli) usage(format string, a ...any) int {
	fmt.Fprintf(c.stderr, "rangka-edge %s: %s\n", c.fs.Name()[len("rangka-edge "):], fmt.Sprintf(format, a...))
	return 2
}

// open loads device.json and opens the queue. The caller closes the queue.
func (c *cli) open() (string, device, *queue.Queue, error) {
	return c.openWith(openQueue)
}

func (c *cli) openWith(opener func(string, device) (*queue.Queue, error)) (string, device, *queue.Queue, error) {
	dir, err := dataDir(*c.dirFlag)
	if err != nil {
		return "", device{}, nil, err
	}
	d, err := loadDevice(dir)
	if err != nil {
		return dir, d, nil, err
	}
	q, err := opener(dir, d)
	return dir, d, q, err
}

func (c *cli) register() func([]string) int {
	kernel := c.fs.String("kernel", "", "kernel base URL")
	code := c.fs.String("code", "", "pairing code")
	name := c.fs.String("name", "", "device name (default: hostname)")
	force := c.fs.Bool("force", false, "replace an existing registration")
	return func([]string) int {
		if *kernel == "" || *code == "" {
			return c.usage("--kernel and --code are required")
		}
		if err := checkKernelURL(*kernel); err != nil {
			return c.usage("--kernel: %v", err)
		}
		dir, err := dataDir(*c.dirFlag)
		if err != nil {
			return c.fail("%v", err)
		}
		if _, err := os.Stat(devicePath(dir)); err == nil {
			if !*force {
				return c.fail("already registered (%s exists); use --force to replace it", devicePath(dir))
			}
			if err := checkNoPending(dir); err != nil {
				return c.fail("%v", err)
			}
		}
		devName := *name
		if devName == "" {
			devName, _ = os.Hostname()
		}
		cl := &edgesync.Client{BaseURL: strings.TrimRight(*kernel, "/")}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		resp, err := cl.Register(ctx, *code, edgesync.DeviceInfo{Name: devName, Platform: runtime.GOOS + "/" + runtime.GOARCH, Version: Version})
		if err != nil {
			return c.fail("%v", err)
		}
		d := device{Kernel: cl.BaseURL, DeviceID: resp.DeviceID, Token: resp.Token, Site: resp.Site, Org: resp.Org,
			Outlet: resp.Outlet, PushMaxItems: resp.Sync.PushMaxItems}
		if err := saveDevice(dir, d); err != nil {
			return c.fail("%v", err)
		}
		fmt.Fprintf(c.stdout, "registered %s (outlet %s, site %s)\n", d.DeviceID, d.Outlet, d.Site)
		return 0
	}
}

// checkKernelURL refuses a non-https kernel URL unless the host is loopback: the pairing code
// and the device token must not cross a network in clear text.
func checkKernelURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not a valid URL", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		h := u.Hostname()
		if h == "localhost" {
			return nil
		}
		if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("http is only allowed for localhost, 127.0.0.1 and ::1; use https")
	}
	return fmt.Errorf("scheme must be https")
}

// checkNoPending refuses to replace a registration while the old device still has unsent items.
func checkNoPending(dir string) error {
	d, err := loadDevice(dir)
	if err != nil {
		return nil // unreadable device.json: nothing to protect by identity, but check the queue below
	}
	q, err := openQueue(dir, d)
	if err != nil {
		return fmt.Errorf("cannot replace the registration: %w", err)
	}
	defer q.Close()
	if n := q.Stats().Pending; n > 0 {
		return fmt.Errorf("cannot replace the registration: %d items are still pending; run `rangka-edge flush` first", n)
	}
	return nil
}

func (c *cli) enqueue() func([]string) int {
	kind := c.fs.String("kind", "", "event kind")
	key := c.fs.String("key", "", "idempotency key (default: generated)")
	actor := c.fs.String("actor", "", "who did it")
	occ := c.fs.String("occurred-at", "", "RFC3339 time (default: now)")
	payload := c.fs.String("payload", "", "JSON object, or - to read stdin")
	return func([]string) int {
		if *kind == "" || *payload == "" {
			return c.usage("--kind and --payload are required")
		}
		if !slices.Contains(edgesync.Kinds, *kind) {
			return c.fail("unknown kind %q (known: %s)", *kind, strings.Join(edgesync.Kinds, ", "))
		}
		at := time.Now().UTC()
		if *occ != "" {
			t, err := time.Parse(time.RFC3339, *occ)
			if err != nil {
				return c.usage("--occurred-at: %v", err)
			}
			at = t
		}
		raw := []byte(*payload)
		if *payload == "-" {
			b, err := io.ReadAll(c.stdin)
			if err != nil {
				return c.fail("reading stdin: %v", err)
			}
			raw = b
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return c.fail("payload must be a JSON object")
		}
		_, d, q, err := c.open()
		if err != nil {
			return c.fail("%v", err)
		}
		defer q.Close()
		k := *key
		if k != "" && !strings.HasPrefix(k, d.DeviceID+":") {
			k = d.DeviceID + ":" + k
		}
		it, added, err := q.Enqueue(queue.NewItem{Key: k, Kind: *kind, Actor: *actor, OccurredAt: at, Payload: raw})
		if err != nil {
			return c.fail("%v", err)
		}
		if added {
			fmt.Fprintf(c.stdout, "queued %s\n", it.Key)
		} else {
			fmt.Fprintf(c.stdout, "already queued %s\n", it.Key)
		}
		return 0
	}
}

type deadJSON struct {
	Key     string `json:"key"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type statusOut struct {
	DeviceID        string     `json:"device_id"`
	Kernel          string     `json:"kernel"`
	Outlet          string     `json:"outlet"`
	Pending         int        `json:"pending"`
	Dead            int        `json:"dead"`
	Done            int        `json:"done"`
	OldestPendingAt string     `json:"oldest_pending_at,omitempty"`
	LastSeq         int64      `json:"last_seq"`
	DeadItems       []deadJSON `json:"dead_items"`
	LastPullAt      string     `json:"last_pull_at,omitempty"`
	PullError       string     `json:"pull_error,omitempty"`
}

func (c *cli) status() func([]string) int {
	asJSON := c.fs.Bool("json", false, "print one JSON object")
	return func([]string) int {
		_, d, q, err := c.openWith(openQueueReadOnly)
		if err != nil {
			return c.fail("%v", err)
		}
		defer q.Close()
		s := q.Stats()
		out := statusOut{DeviceID: d.DeviceID, Kernel: d.Kernel, Outlet: d.Outlet, Pending: s.Pending, Dead: s.Dead,
			Done: s.Done, LastSeq: s.LastSeq, DeadItems: []deadJSON{}}
		if !s.OldestPendingAt.IsZero() {
			out.OldestPendingAt = s.OldestPendingAt.UTC().Format(time.RFC3339)
		}
		for _, it := range q.DeadItems() {
			out.DeadItems = append(out.DeadItems, deadJSON{it.Key, it.Code, it.Message})
		}
		if dir, err := dataDir(*c.dirFlag); err == nil {
			if ref, err := refdata.Open(dir); err == nil {
				if rs, err := ref.State(); err == nil {
					if !rs.PulledAt.IsZero() {
						out.LastPullAt = rs.PulledAt.UTC().Format(time.RFC3339)
					}
					out.PullError = rs.LastError
				}
			}
		}
		if *asJSON {
			b, _ := json.Marshal(out)
			fmt.Fprintln(c.stdout, string(b))
			return 0
		}
		oldest := "none"
		if out.OldestPendingAt != "" {
			oldest = out.OldestPendingAt
		}
		fmt.Fprintf(c.stdout, "device:  %s\nkernel:  %s\noutlet:  %s\npending: %d\ndead:    %d\ndone:    %d\noldest pending: %s\nlast seq: %d\n",
			out.DeviceID, out.Kernel, out.Outlet, out.Pending, out.Dead, out.Done, oldest, out.LastSeq)
		lastPull := "never"
		if out.LastPullAt != "" {
			lastPull = out.LastPullAt
		}
		fmt.Fprintf(c.stdout, "last pull: %s\n", lastPull)
		if out.PullError != "" {
			fmt.Fprintf(c.stdout, "pull error: %s\n", out.PullError)
		}
		for _, di := range out.DeadItems {
			fmt.Fprintf(c.stdout, "dead: %s %s %s\n", di.Key, di.Code, di.Message)
		}
		return 0
	}
}

func newRunner(d device, q *queue.Queue, logf func(string, ...any)) *runner.Runner {
	return &runner.Runner{
		Queue:     q,
		Pusher:    &edgesync.Client{BaseURL: d.Kernel, Token: d.Token},
		BatchSize: d.PushMaxItems,
		Logf:      logf,
	}
}

func (c *cli) flush() func([]string) int {
	return func([]string) int {
		_, d, q, err := c.open()
		if err != nil {
			return c.fail("%v", err)
		}
		defer q.Close()
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		rep, err := newRunner(d, q, nil).Flush(ctx)
		if err != nil {
			return c.fail("%v", err)
		}
		fmt.Fprintf(c.stdout, "pushed %d, duplicates %d, rejected %d\n", rep.Pushed, rep.Duplicates, rep.Rejected)
		return 0
	}
}

func (c *cli) run() func([]string) int {
	updateURL := c.fs.String("update-url", "", "release manifest URL (default: update.json, the kernel's config or the built-in URL)")
	return func([]string) int {
		dir, d, q, err := c.open()
		if err != nil {
			return c.fail("%v", err)
		}
		defer q.Close()
		ctx, stop := signal.NotifyContext(stopCtx, syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		logf := func(f string, a ...any) { fmt.Fprintf(c.stderr, time.Now().Format(time.RFC3339)+" "+f+"\n", a...) }
		fmt.Fprintf(c.stderr, "running as %s against %s\n", d.DeviceID, d.Kernel)
		ref, err := startPull(ctx, dir, d, logf)
		if err != nil {
			return c.fail("%v", err)
		}
		rn := newRunner(d, q, logf)
		go heartbeatLoop(ctx, &edgesync.Client{BaseURL: d.Kernel, Token: d.Token}, func() edgesync.Heartbeat {
			hb := beat(q, rn, ref, nil)
			hb.Update = updateHeartbeat(dir)
			return hb
		}, logf)
		go c.autoUpdate(ctx, dir, d, ref, *updateURL, logf, cancel)
		err = rn.Run(ctx)
		if err == nil || errors.Is(err, context.Canceled) {
			return 0
		}
		return c.fail("%v", err)
	}
}

func (c *cli) devKernel() func([]string) int {
	addr := c.fs.String("addr", "127.0.0.1:8787", "listen address")
	code := c.fs.String("code", "", "pairing code to accept")
	return func([]string) int {
		if *code == "" {
			return c.usage("--code is required")
		}
		stub := kernelstub.New()
		stub.AddPairingCode(*code, "dev-outlet")
		ln, err := net.Listen("tcp", *addr)
		if err != nil {
			return c.fail("%v", err)
		}
		srv := &http.Server{Handler: stub.Handler(), ReadHeaderTimeout: 10 * time.Second}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		fmt.Fprintf(c.stdout, "dev kernel on http://%s (pairing code %s)\n", ln.Addr(), *code)
		go func() {
			<-ctx.Done()
			sc, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			srv.Shutdown(sc)
		}()
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return c.fail("%v", err)
		}
		return 0
	}
}
