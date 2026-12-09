# Rangka Edge

**The Rangka agent that runs at the outlet.** It runs the device connectors that the kernel can't run from a server:
receipt printers, barcode scanners, cash drawers, scales and RFID readers. It keeps working when the internet is down,
and syncs with the Rangka kernel when the connection comes back.

> **Status: first cut (November 2026).** The durable queue, `edge-sync/v1` push and the CLI work end to end
> against a stub kernel. Printing works without the kernel: `print` lays out a cashier receipt or a kitchen ticket as
> ESC/POS and sends it to a network (raw TCP 9100) or USB/serial printer, and `printer-sim` stands in for a printer.
> Device connectors (`via: device`) and printing driven by the kernel wait for edge-sync in the kernel. The design is in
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
| `cmd/rangka-edge` | The binary: `register`, `enqueue`, `status`, `flush`, `run`, `serve`, `dev-kernel`, `print`, `printer-sim`, `devices`, `version` |
| `internal/printsvc` | The local print endpoint of `serve`: durable spool, print worker, `/v1/print` with token and CORS |
| `internal/escpos` | ESC/POS builder (80 mm = 48 columns, 58 mm = 32) and a decoder that shows a job as the paper reads |
| `internal/printdoc` | Layouts: `receipt` (same order and words as module pos's `pos_receipt` print format) and `kitchen` (no prices, big item lines) |
| `internal/transport` | Generic hardware transports; printers today: `tcp://host[:9100]` and `file:/dev/...` (a serial or Bluetooth device file must answer an ESC/POS status query before and after each job, so a printer that is off fails the job instead of "printing" into the OS buffer; `?status=0` for a printer that never answers) |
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
rangka-edge printer-sim --listen 127.0.0.1:9100 &              # shows each job as text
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
  means the bytes reached the printer's socket (raw 9100 has no acknowledgement), not that the paper came out.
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
last complete reference data pull, and under `serve` each printer's last outcome (`ok`, `error` with the reason, or
`unknown` before its first job). The kernel shows it in its device list and tells head office when a device that had
events queued goes quiet for 15 minutes. A failed heartbeat is ignored until the next minute; a revoked device stops.

The queue is an append-only `queue.log` in `<dir>/queue/`: one CRC-checked JSON record per line, fsync per write.
A torn last line (power cut) is truncated on open. The protocol types live in `internal/edgesync` until rangka-os
ships `kernel/pkg/edgesync` at a tagged release.

## Build

```bash
go build -o bin/rangka-edge ./cmd/rangka-edge
./bin/rangka-edge version
```

## Licence

Elastic License 2.0 (ELv2), see `LICENSE`. Copyright 2026 Saga Tekno Studio.
