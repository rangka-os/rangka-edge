# Rangka Edge

**The Rangka agent that runs at the outlet.** It runs the device connectors that the kernel can't run from a server:
receipt printers, barcode scanners, cash drawers, scales and RFID readers. It keeps working when the internet is down,
and syncs with the Rangka kernel when the connection comes back.

> **Status: first cut (November 2026).** The durable queue, `edge-sync/v1` push and the CLI work end to end
> against a stub kernel. Printing works without the kernel: `print` lays out a cashier receipt or a kitchen ticket as
> ESC/POS and sends it to a network (raw TCP 9100) or USB/serial printer, and `printer-sim` stands in for a printer.
> Barcode scanners and weighing scales run under `serve` and reach the cashier screen and the kernel (`device.read`);
> the agent updates itself from signed releases. Printing driven by the kernel waits for edge-sync in the kernel. The design is in
> [rangka-os/docs/contracts/0003-edge-and-devices.md](https://github.com/rangka-os/rangka-os/blob/main/docs/contracts/0003-edge-and-devices.md).

Part of the Rangka family: [rangka-os](https://github.com/rangka-os/rangka-os) (kernel) ·
[rangka-apps](https://github.com/rangka-os/rangka-apps) · [rangka-connectors](https://github.com/rangka-os/rangka-connectors) ·
**rangka-edge**

## How it fits

```
 rangka-connectors   escpos_printer/connector.rk   (via: device)   ← what the device does
        │ installed on a site
 rangka-os kernel    sends the site's device connectors to each paired Edge
        │ edge-sync/v1
 rangka-edge         runs them against local hardware, queues events offline, syncs back
        │ USB · serial · Bluetooth · network
 printer · scanner · cash drawer · RFID
```

Modules in rangka-apps decide what a device event means. The same `rfid.tag_read` can be attendance in HR, stock
movement in a warehouse, or check-in at a clinic.

## Layout

| Path | What |
| --- | --- |
| `cmd/rangka-edge` | The binary: `register`, `enqueue`, `status`, `flush`, `run`, `serve`, `dev-kernel`, `print`, `print-test`, `printer-sim`, `printer-status`, `devices`, `device-sim`, `update`, `service`, `version` |
| `cmd/rangka-edge-release` | Release tool (runs in CI, never at an outlet): `keygen`, `pubkey`, `sign`, `verify` of release manifests |
| `internal/devices` | Barcode scanners and weighing scales: transports, protocols, the device manager, `/v1/devices` and `device.read` events; `sim` stands in for a scale and a scanner |
| `internal/serial` | Serial ports with a line setting (baud, data bits, parity, stop bits) on Linux, macOS and Windows |
| `internal/update` | Signed self-update: manifest and Ed25519 signature, version order, staged rollout, download, swap, rollback |
| `internal/printsvc` | The local print endpoint of `serve`: durable spool, print worker, `/v1/print` with token and CORS |
| `internal/escpos` | ESC/POS builder (80 mm = 48 columns, 58 mm = 32) and a decoder that shows a job as the paper reads |
| `internal/printdoc` | Layouts: `receipt` (same order and words as module pos's `pos_receipt` print format) and `kitchen` (no prices, big item lines) |
| `internal/transport` | Generic hardware transports; printers today: `tcp://host[:9100]` and `file:/dev/...` (a serial or Bluetooth device file must answer an ESC/POS status query before and after each job, so a printer that is off fails the job instead of "printing" into the OS buffer; `?status=0` for a printer that never answers), and real-time status (DLE EOT 1 to 4) |
| `internal/printersim` | A network printer for tests and `printer-sim`: takes jobs on raw TCP and answers DLE EOT with a paper, cover and error state |
| `internal/runner` | Pushes the queue to the kernel with backoff (device connectors come later) |
| `internal/queue` | Durable local queue with idempotency keys |
| `internal/edgesync` | The `edge-sync/v1` client and types, plus `kernelstub`, a fake kernel for tests |

Shared types (the `.rk` reader, connector schema, CEL) come from `github.com/rangka-os/rangka-os/kernel/pkg/...` at a
pinned `rangka-os` release. They are moved out of `kernel/internal` as the first step of 0003.

## Commands

A local walkthrough with the stub kernel (use any data dir with `--dir`, or set `RANGKA_EDGE_DIR`):

```bash
rangka-edge dev-kernel --code ABCD2345 &                       # stub kernel on 127.0.0.1:8787
rangka-edge register --kernel http://127.0.0.1:8787 --code ABCD2345
rangka-edge enqueue --kind screen.write --key s-1 --actor 12 --payload '{"model":"pos_sale","op":"create","submit":true,"name":"STRK-DGO-K1-2611-00001","body":{"total":25000}}'
rangka-edge status                                             # pending 1
rangka-edge flush                                              # pushed 1, duplicates 0, rejected 0
```

`rangka-edge run` keeps pushing until SIGINT or SIGTERM. `status --json` prints one JSON object for scripts.
`status` works while `run` is active; `enqueue` and `flush` are refused then ("queue is in use by another rangka-edge process (stop `rangka-edge run` first)").

### Printing

```bash
rangka-edge printer-sim --listen 127.0.0.1:9100 &              # shows each job as text (stdin: paper out, cover open ...)
curl -s -H "Authorization: Bearer $TOKEN" $KERNEL/api/v1/r/pos_sale/STRK-DGO-2611-00001 > sale.json
rangka-edge print --printer tcp://127.0.0.1:9100 --outlet-name "Outlet Dago" --drawer sale.json
rangka-edge print --printer tcp://127.0.0.1:9100 --layout kitchen --station Dapur sale.json
rangka-edge print --preview sale.json                           # no printer: the text on stdout
```

A job file is the pos_sale record (bare, or the kernel's `{"record": ...}`), or `{"doc": record, "header": {name,
address, phone, npwp, footer}, "outlet_name", "layout", "station", "copy", "drawer", "qr", "qr_label"}`. Text goes out
as plain ASCII (accents folded) unless a code page is set, because printers differ in their default code page. On a registered Edge every print queues
`print.done` or `print.failed` (key `<device>:print:<job>:done|failed`, payload: record, layout, printer, bytes, error), so head
office sees it once the kernel speaks edge-sync; `--job` makes a retry the same event. While `run` holds the queue the
print still goes out and the event is not queued (a note on stderr); `serve` owns both.

### Setting up a printer (test page)

```bash
rangka-edge print-test --printer tcp://192.168.1.50:9100 --cols 32 --logo logo.png --code-page pc858
rangka-edge print-test --printer file:/dev/usb/lp0 --qr "$(cat qris-outlet.txt)"   # the outlet's own QRIS
```

The page shows the paper width, the code page with accented letters, and one QRIS payload twice: `QR 1` with the
printer's own command and `QR 2` drawn as an image, with its length and last characters to compare against what the
phone reads. QR 1 reads: keep `"qr": "native"`; only QR 2 reads: set `"qr": "image"`. Without `--qr` it prints a
sample dynamic QRIS (valid frame and CRC, made-up merchant "RANGKA TES"), which any QR reader decodes but a payment
app refuses; print the outlet's own static QRIS to check a payment app. Nothing is queued for a test page.

Printers checked on paper (issue #11 asks for three; add a row per printer, with the date):

| Printer | Link | Paper | QR 1 native | QR 2 image | Logo | Code page |
|---|---|---|---|---|---|---|
| Panda PRJ-58B (Rongta RPP210A) | USB | 58 mm | pending | pending | prints (with the wake preamble) | pending |
| (second printer) | | | | | | |
| (third printer) | | | | | | |

### Printer status (DLE EOT)

Raw 9100 has no acknowledgement: a network printer out of paper takes the bytes and prints nothing. So a printer that
speaks ESC/POS real-time status (Epson, Xprinter, Rongta and most LAN receipt printers) is asked `DLE EOT 1` to `4`:

- **Before each job** on the job's own connection (after the wake preamble): paper out, the cover open, or an error
  (cutter jammed, head too hot, unrecoverable) fails the try before any byte of the job goes out, so it is retried and
  `print.failed` says why. Paper near its end still prints. Each query has 1 s; a printer that does not answer gets
  the job as before and is not asked before its jobs for the next 5 minutes, so status never blocks printing.
- **Every 30 s under `serve`** on a connection of its own (never while a job is printing to it; a job waits at most
  the poll's timeouts): the heartbeat then shows a printer out of paper or switched off before the next receipt fails.
- `?status=0` on the address (`tcp://192.168.1.50:9100?status=0`) never asks: a printer that is not ESC/POS.

```bash
rangka-edge printer-status --printer tcp://192.168.1.50:9100          # ready (paper ok, cover closed, online true ...)
rangka-edge printer-status --printer file:/dev/rfcomm0 --json
rangka-edge printer-sim --paper out                                   # a simulator out of paper; type "paper ok" to refill
```

### Local print endpoint (`serve`)

`rangka-edge serve` is the outlet's one long-running process (draft contract 0045 §1 in Juragan's proposals, for
rangka-os): it holds the queue and pushes it like `run` when the device is registered, and takes print jobs from the
cashier screen on the same device.

```bash
rangka-edge serve --printer kasir=tcp://192.168.1.50:9100 --printer dapur=tcp://192.168.1.51:9100 \
  --route receipt=kasir --route kitchen=dapur --origin https://tahu-contoh.juragan.id
curl -s -H "Authorization: Bearer $(cat "$RANGKA_EDGE_DIR/print-token")" -d @job.json http://127.0.0.1:9180/v1/print
```

- `POST /v1/print {job_id, model, name, layout, printer?, record, copy?, drawer?}`: `202 {state: queued}` once the job
  is written to `<dir>/spool/queued/` (fsync, rename); a worker prints it on the printer of its layout (or the one it
  names, or the only one). `job_id` is the screen's outbox key + layout: a resend answers with the job's state
  (`200 done`, `202 queued`) and prints nothing. A failed try waits (2 s, 4 s, ... 64 s) without holding up the other
  printer's jobs; after 5 tries the job moves to `spool/failed/`. Every try queues `print.done` or `print.failed`
  (key `<device>:print:<job_id>:<try>:done|failed`) on a registered device.
- A job that gave up is tried again when the screen sends the same `job_id` again (5 more tries). Printing is at
  least once: a stop after the paper came out but before the job is marked done prints it again on restart. `done`
  means the bytes reached the printer's socket (raw 9100 has no acknowledgement), not that the paper came out; a
  printer that answers DLE EOT is checked before the job (paper, cover, errors), see "Printer status".
- The cash drawer opens only for a paid receipt (`docstatus` 1) that is not a copy, on its first try; the event's
  `drawer` says whether it opened.
- An Edge that is not registered yet (before pairing) prints without events and never opens the cash drawer: nothing
  would show the kernel who opened it.
- `GET /v1/health` (printers, layouts, device) and `GET /v1/jobs/<job_id>` (state, tries, error).
- Safety: loopback only (`--listen` refuses other addresses), `Authorization: Bearer <print-token>` (made on first
  start in `<dir>/print-token`, mode 0600), and a browser `Origin` must be exactly one of `--origin` (https, or http
  on localhost, 127.0.0.1 or [::1]); preflights answer CORS and Chrome's private network access. The printer map lives on the Edge
  (`<dir>/printers.json` with `printers`, `layouts`, `origins`, `cols`, plus the flags), never in `.rk` files.
- Printer options in the same `printers.json` (also `print --logo --qr-image --code-page`):
  - `logo`: a PNG on this computer printed above the receipt's business name, half the paper wide (`GS v 0` raster,
    mid-grey threshold, transparent as white);
  - `qr`: `native` (default, `GS ( k`) or `image` for printers without the native command. A job's `qr` (e.g. a QRIS
    payload to pay a bill) prints after the payments under `qr_label`. A native code gets 6-dot modules, or the
    largest that keep the symbol and its quiet zone on the paper (a 300-byte dynamic QRIS prints at 4 dots on 58 mm);
    a payload over 700 bytes, too long for the buffer of common 58 mm printers, prints as an image instead. The image
    is drawn by `internal/qrcode`, a standard-library encoder checked against zxing-cpp
    (`internal/qrcode/testdata/verify_decode.py`);
  - `code_page`: `pc437`, `pc850`, `pc858` or `wpc1252` prints the letters that page holds as they are (`é`, `ñ`, `€`
    in PC858 and WPC1252), selected with Epson's `ESC t` number (0, 2, 19, 16); `pc858:19` names the number for a
    printer whose table differs. Without it letters fold to ASCII (`é` → `e`), which every printer prints. The tables
    are generated from Python's codecs (`internal/escpos/testdata/gen_codepages.py`).
- Open for Dede (0045): the screen talking to localhost versus the kernel relaying print jobs through edge-sync.

## Scanners and scales (`devices`)
`serve` runs the outlet's barcode scanners and weighing scales next to its printers (rangka-edge#10). Which port a
device is on is a fact of the PC, like the printer map: `<dir>/devices.json` or `--device`, never `.rk` files.

```json
{"devices": {
  "timbangan": {"driver": "scale", "address": "serial:COM3?mode=9600-8N1", "protocol": "ascii"},
  "pemindai":  {"driver": "scanner", "address": "serial:/dev/ttyACM0"},
  "timbangan2": {"driver": "scale", "address": "serial:/dev/ttyUSB0?baud=2400&data=7&parity=even", "protocol": "toledo", "unit": "kg"},
  "dymo":      {"driver": "scale", "address": "hid:/dev/hidraw2"}
}}
```

```bash
rangka-edge serve --printer kasir=tcp://192.168.1.50:9100 --device timbangan=scale:serial:COM3?baud=9600,protocol=ascii
rangka-edge devices ports                         # serial and HID devices found on this PC
rangka-edge devices read timbangan                # one settled weight, to check the protocol and baud rate
rangka-edge devices watch                         # every scan and weight as JSON lines
rangka-edge device-sim --driver scale --protocol toledo --listen 127.0.0.1:9200   # stdin: 1.234 settled, ~1.234 moving
```

- **Addresses:** `serial:<port>` (`/dev/ttyUSB0`, `/dev/serial/by-id/...`, `/dev/cu.usbserial-1`, `COM3`) with
  `?baud=&data=&parity=&stop=` or `?mode=9600-7E1` (default 9600 8N1); `hid:<path>` (Linux `/dev/hidrawN`, a Windows
  `\\?\hid#vid_...` path); `tcp://host:port` (a serial-to-network converter, or `device-sim`).
- **Scanner protocols:** `line` (default on serial and TCP: the code and CR/LF, an AIM `]E0` prefix becomes the
  symbology, GS1 `]C1`/`]d2` codes keep it for the screen's GS1 parser; a code without a suffix is taken after
  100 ms quiet), `hid-pos` (default on HID: USB HID POS mode), `hid-keyboard` (a keyboard-mode scanner's HID reports;
  the keys also reach the focused window, so prefer HID POS mode or plain keyboard wedge).
- **Scale protocols:** `ascii` (default: `ST,GS,+  1.234kg` and relatives sent by CAS, A&D and most indicators;
  ST stable, US moving, OL overload), `mt-sics` (Mettler Toledo, polled with `SI`), `toledo` (8217, polled with `W`),
  `nci` (Weigh-Tronix / Avery Berkel / Brecknell, polled with `W` CR), `hid-scale` (USB HID scales such as Dymo).
  Polled scales are asked every `poll_ms` (250 ms). Weights are kept in milligrams, exactly (no floats).
- **Endpoints** (behind the print endpoint's origin and token check):
  - `GET /v1/devices`: each device's status (`ok`, `error` with the reason, `unknown`, `disabled`) and a scale's last
    reading.
  - `GET /v1/devices/events?after=<seq>&wait=<s>`: scans (`scanner.scanned {code, symbology}`) and new settled
    weights (`scale.weighed`, once per item placed) after `seq`, waiting up to 25 s (long poll; the browser's fetch
    can send the token, EventSource cannot). Without `after` it answers the newest `seq` at once, so a screen that
    just opened does not replay old scans.
  - `POST /v1/devices/<scale>/read {item?, set?}`: a settled, positive weight that arrived after the request (a
    reading from before could be the previous item's), within 3 s; `409 weight_unstable | weight_zero |
    weight_overload | scale_error`, `503 device_offline`, `504 no_reading`. With `item` (looked up in the pulled set
    `item`, or `set`) it also answers the sale line: `{item, qty, uom, weight_mg}` with qty in the item's selling unit
    (`sales_uom`, else `stock_uom`): Kg 3 decimals, Ons 2, Gram whole grams; another unit is `422 uom_not_weight`.
- **Events to the kernel:** on a registered device every scan and every weight taken through `read` is queued as
  `device.read` (key `<device>:device:<name>:<ns>`) with payload `{device, connector, trigger, data}`:
  `barcode_scanner` / `scanner.scanned` / `{code, symbology?}` and `weighing_scale` / `scale.weighed` / `{mg, value,
  unit, stable, item?, qty?, uom?}`. Settled weights nobody took stay on this PC.
- **Device connectors:** when the kernel's config lists the site's `via: device` connectors (`connectors`, 0006 §4),
  a scanner runs only if `barcode_scanner` is installed and a scale only if `weighing_scale` is; a config without the
  list (today's kernel) runs every configured device. `serve` reopens a device that fails or is unplugged (1 s
  doubling to 30 s) and the heartbeat lists each device's status.

## Self-update (`update`)
The agent replaces itself with signed releases (rangka-edge#9); the steps are in `internal/update/doc.go`.

- **Trust:** a release's `manifest.json` is signed with Ed25519; the public key is built into release binaries
  (`-X .../internal/update.releaseKeys=<base64>`, more than one for a key change). A build without a key (every
  `go build` without it) never updates. The manifest names per platform the binary's URL, size and SHA-256: a binary
  that differs in one byte is refused before it runs, and so is a manifest edited after signing or signed by another
  key.
- **No downgrade:** only a version newer than the running one installs, so replaying an old signed manifest does
  nothing; a version that failed on this device is never tried there again.
- **Staged rollout:** the signed manifest may carry `rollout: {outlets: [...], percent: N}`: the named outlets get it,
  plus a stable N % of the other devices (a hash of version and device id). Re-signing with a higher percent widens
  it. The kernel's config may also carry `update: {manifest_url, version}`; `version` holds this outlet at exactly
  that release.
- **Install:** download to `<dir>/update/download`, `<new> version` must print the manifest's version, then renames in
  the binary's directory (`rangka-edge` → `rangka-edge.old`, new → `rangka-edge`; Windows allows renaming a running
  `.exe`), state `installed` in `<dir>/update/state.json`, and `serve`/`run` restart themselves (exec in place on
  Linux and macOS, a new process on Windows).
- **Health and rollback:** the new version is on trial until it has been up for a minute (`committed`, the old file
  removed). If it exits with an error before that, or starts a second time without committing (it crashed or was
  killed), `rangka-edge.old` comes back, starts, and the version is refused. Stopping it on purpose within the minute
  is not a failure.
- **Where releases come from:** `--update-url`, else `<dir>/update.json` (`{"manifest_url", "auto", "check_hours"}`;
  `file:` paths work for a USB stick), else the kernel's config, else the release build's default (the newest GitHub
  release). `serve` and `run` check a minute and a half after start and then every 6 hours; `auto: false` leaves it
  to `rangka-edge update check|apply|rollback|status`. The heartbeat carries the outcome (`update: {state, version,
  error, checked_at}`).
- **Releasing:** `rangka-edge-release keygen --out release.key` once (keep the key offline, put it in the
  `RANGKA_EDGE_SIGNING_KEY` secret); a tag `v1.2.0` runs `.github/workflows/release.yml`, which builds seven platforms,
  signs and publishes. Running that workflow by hand with a tag, `percent` and `outlets` re-signs the manifest for a
  staged rollout. The binary's directory must be writable by the user the agent runs as.

## Reference data (pull)
`rangka-edge pull` (once), `run` and `serve` (at start, then every `sync.pull_interval_s` of the kernel's config,
60 s by default) copy the device's reference data (contract 0058 §7): `GET /api/v1/edge/config` with `If-None-Match`
(an unchanged config is a 304) and every set it names from `GET /api/v1/edge/data/<set>` page by page. The copy lives
in `<dir>/refdata/` (`config.json`, `sets/<set>.json`, `state.json`), each file written to a temporary name, fsynced
and renamed. A set is swapped only after its last page arrived, so a line cut mid-pull keeps the whole previous copy and
the time of the last complete pull; a set the config no longer names is dropped; a failed pull is tried again after
2 s doubling up to the interval; a revoked device stops pulling. `status` shows `last pull` and the last error.
`serve` also answers, behind the print endpoint's origin and token check, `GET /v1/refdata` (`{config, state}`) and
`GET /v1/refdata/<set>` (`{set, pulled_at, items: [{name, row}]}`, 404 `data_not_pulled` before a complete pull), so a
screen on the same PC reads the last complete pull while the kernel is out of reach. The data is read-only at the
outlet: the kernel wins (0006 §5.3).

## Heartbeat
`run` and `serve` send `POST /api/v1/edge/heartbeat` (contract 0058 §11) at start and every minute: the agent's
version and platform, the queue (pending, dead as rejected, oldest pending), the last push the kernel answered, the
last complete reference data pull, and under `serve` each printer's state: its last outcome (`ok`, `error` with the
reason, or `unknown` before its first job), overridden by a newer status poll when the printer answers DLE EOT
(paper out is `error` "printer paper is out", which today's kernel shows as any printer error) or cannot be reached.
A printer that answered also carries `paper` (`ok`, `near_end`, `out`), `cover` (`closed`, `open`), `online` and
`checked_at`; these keys are additive and a kernel that does not read them ignores them (rangka-os 0058 §11 keeps
`name`, `status`, `error`). The kernel shows it in its device list and tells head office when a device that had
events queued goes quiet for 15 minutes. A failed heartbeat is ignored until the next minute; a revoked device stops.

The queue is an append-only `queue.log` in `<dir>/queue/`: one CRC-checked JSON record per line, fsync per write.
A torn last line (power cut) is truncated on open. The protocol types live in `internal/edgesync` until rangka-os
ships `kernel/pkg/edgesync` at a tagged release.

## Windows

`serve` runs on Windows 10/11 and Server (amd64 and arm64). The queue's directory lock is `LockFileEx` there (`flock`
on Linux and macOS), so a second `rangka-edge` on the same data directory is refused on every platform. Install it as
a service from a terminal opened as Administrator:

```powershell
rangka-edge.exe register --kernel https://<site> --code <pairing-code>
rangka-edge.exe service install -- --printer kasir=tcp://192.168.1.50:9100 --origin https://<site>
rangka-edge.exe service status        # running; also start, stop, uninstall; --name for a second agent
```

The service is `serve --dir <the data directory of the user who installed it>` plus the flags after `--` (checked at
install), starts with the computer as LocalSystem, writes its output to `<dir>\service.log` (started over past
10 MB), and restarts 5 s, 15 s and 60 s after a failure. A self-update restarts through the same recovery: the
service exits with code 3 and Windows starts the new binary. The binary's directory must be writable by LocalSystem
(any folder under Program Files is). On Linux run `serve` under systemd and on macOS under launchd; `service` is for
Windows only.

## Build

```bash
go build -o bin/rangka-edge ./cmd/rangka-edge
./bin/rangka-edge version
```

## Licence

Elastic License 2.0 (ELv2), see `LICENSE`. Copyright 2026 Saga Tekno Studio.
