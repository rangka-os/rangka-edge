package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rangka-os/rangka-edge/internal/escpos"
	"github.com/rangka-os/rangka-edge/internal/printersim"
)

const saleJob = `{"doc": {"name": "STRK-DGO-2611-00001", "date": "2026-11-11", "docstatus": 1,
 "items": [{"description": "Tahu goreng original", "qty": 2, "rate": 15000, "amount": 30000}],
 "grand_total": 30000, "payments": [{"method": "cash", "amount": 50000}], "change_amount": 20000},
 "header": {"name": "Tahu Contoh"}, "outlet_name": "Outlet Dago"}`

func TestCLIPrintPreview(t *testing.T) {
	c, out, e := exec(t, saleJob, "print", "--preview", "-")
	if c != 0 || !strings.Contains(out, "Kembalian                              Rp 20.000") || !strings.Contains(out, "[POTONG]") {
		t.Fatalf("preview: %d %q %s", c, out, e)
	}
	c, out, _ = exec(t, saleJob, "print", "--preview", "--layout", "kitchen", "--cols", "32", "-")
	if c != 0 || !strings.Contains(out, "DAPUR") || strings.Contains(out, "Rp") {
		t.Fatalf("kitchen preview: %d %q", c, out)
	}
}

func TestCLIPrintUsage(t *testing.T) {
	if c, _, _ := exec(t, saleJob, "print", "-"); c != 2 {
		t.Fatalf("no printer: exit %d", c)
	}
	if c, _, _ := exec(t, saleJob, "print", "--printer", "lpt1", "-"); c != 2 {
		t.Fatalf("bad printer: exit %d", c)
	}
	if c, _, _ := exec(t, saleJob, "print", "--preview", "--layout", "label", "-"); c != 2 {
		t.Fatalf("bad layout: exit %d", c)
	}
	if c, _, _ := exec(t, `{"doc":{}}`, "print", "--preview", "-"); c != 1 {
		t.Fatalf("no record name: exit %d", c)
	}
}

// A registered Edge queues print.done for a printed job and print.failed (exit 1) when the printer is unreachable.
func TestCLIPrintQueuesEvents(t *testing.T) {
	dir, srv := registerStub(t)
	defer srv.Close()
	paper := filepath.Join(t.TempDir(), "lp0")
	c, out, e := exec(t, saleJob, "print", "--dir", dir, "--printer", "file:"+paper, "--job", "j1", "--drawer", "-")
	if c != 0 || !strings.Contains(out, "printed receipt STRK-DGO-2611-00001") || !strings.Contains(e, "queued print.done") {
		t.Fatalf("print: %d %q %q", c, out, e)
	}
	b, _ := os.ReadFile(paper)
	if txt := escpos.Decode(b); !strings.Contains(txt, "TOTAL                                  Rp 30.000") || !strings.HasSuffix(txt, "[LACI]\n") {
		t.Fatalf("paper: %q", txt)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	c, _, e = exec(t, saleJob, "print", "--dir", dir, "--printer", "tcp://"+addr, "--job", "j2", "-")
	if c != 1 || !strings.Contains(e, "queued print.failed") {
		t.Fatalf("unreachable printer: %d %q", c, e)
	}
	_, out, _ = exec(t, "", "status", "--dir", dir, "--json")
	var s statusJSON
	if err := json.Unmarshal([]byte(out), &s); err != nil || s.Pending != 2 {
		t.Fatalf("status: %v %q", err, out)
	}
	// j2 printed on retry: its print.done is a new event next to the failure
	if c, _, e := exec(t, saleJob, "print", "--dir", dir, "--printer", "file:"+paper, "--job", "j2", "-"); c != 0 || !strings.Contains(e, "queued print.done") {
		t.Fatalf("retry: %d %q", c, e)
	}
	_, out, _ = exec(t, "", "status", "--dir", dir, "--json")
	_ = json.Unmarshal([]byte(out), &s)
	if s.Pending != 3 {
		t.Fatalf("after retry: %q", out)
	}
	// the same job id again is the same event: still three pending
	exec(t, saleJob, "print", "--dir", dir, "--printer", "file:"+paper, "--job", "j1", "-")
	_, out, _ = exec(t, "", "status", "--dir", dir, "--json")
	_ = json.Unmarshal([]byte(out), &s)
	if s.Pending != 3 {
		t.Fatalf("a repeated job id queued twice: %q", out)
	}
}

func TestCLIPrintUnregistered(t *testing.T) {
	paper := filepath.Join(t.TempDir(), "lp0")
	c, _, e := exec(t, saleJob, "print", "--dir", t.TempDir(), "--printer", "file:"+paper, "-")
	if c != 0 || !strings.Contains(e, "not registered") {
		t.Fatalf("%d %q", c, e)
	}
}

func TestCLIPrintTest(t *testing.T) {
	c, out, e := exec(t, "", "print-test", "--preview", "--cols", "32", "--code-page", "pc858")
	if c != 0 || !strings.Contains(out, "TES PRINTER") || !strings.Contains(out, "Code page: pc858, ESC t 19") ||
		!strings.Contains(out, "QR 1: perintah printer\n[QR 000201010212") || !strings.Contains(out, "QR 2: gambar\n[GAMBAR ") {
		t.Fatalf("preview: %d %q %s", c, out, e)
	}
	paper := filepath.Join(t.TempDir(), "lp0")
	c, out, e = exec(t, "", "print-test", "--printer", "file:"+paper, "--qr", "HALO")
	b, _ := os.ReadFile(paper)
	if c != 0 || !strings.Contains(out, "printed a test page") || !strings.Contains(escpos.Decode(b), "[QR HALO]") || strings.Contains(e, "queued") {
		t.Fatalf("print: %d %q %q", c, out, e)
	}
	for _, args := range [][]string{{"print-test"}, {"print-test", "--preview", "extra"}, {"print-test", "--preview", "--qr", strings.Repeat("x", 3000)}} {
		if c, _, _ := exec(t, "", args...); c != 2 {
			t.Errorf("%v: exit %d, want 2", args, c)
		}
	}
	if c, _, _ := exec(t, "", "print-test", "--preview", "--code-page", "cp999"); c != 1 {
		t.Errorf("unknown code page: exit %d, want 1", c)
	}
}

func TestPrinterStatusCommand(t *testing.T) {
	sp := &printersim.Printer{}
	sp.SetPaper(printersim.PaperOut)
	addr := simAddr(t, sp)
	c, out, e := exec(t, "", "printer-status", "--printer", addr, "--json")
	if c != 0 || !strings.Contains(out, `"paper":"out"`) || !strings.Contains(out, `"ready":false`) || !strings.Contains(out, "paper is out") {
		t.Fatalf("paper out: %d %s %s", c, out, e)
	}
	sp.SetPaper(printersim.PaperOK)
	if c, out, _ = exec(t, "", "printer-status", "--printer", addr); c != 0 || !strings.Contains(out, ": ready (paper ok, cover closed, online true") {
		t.Fatalf("ready: %d %s", c, out)
	}
	if c, _, e = exec(t, "", "printer-status", "--printer", "file:"+t.TempDir()+"/x.bin?status=0"); c != 1 || !strings.Contains(e, "not available") {
		t.Fatalf("status=0: %d %s", c, e)
	}
}
