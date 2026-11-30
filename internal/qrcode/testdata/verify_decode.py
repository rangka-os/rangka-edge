"""Decodes the symbols a dump holds with zxing-cpp (an independent decoder) and checks each gives its data back.

Not run in CI (it needs Python with zxing-cpp and numpy). Regenerate and check:
    QR_DUMP=/tmp/qr.json go test ./internal/qrcode -run TestDumpForDecoder        # 200 random payloads, v1-37
    QR_DUMP=$PWD/internal/qrcode/testdata/decoded.json QR_GOLDEN=1 go test ./internal/qrcode -run TestDumpForDecoder
    python -I internal/qrcode/testdata/verify_decode.py /tmp/qr.json
"""
import json, sys, numpy as np, zxingcpp
cases = json.load(open(sys.argv[1])); bad = 0; vers = set()
for c in cases:
    m = np.array([[0 if ch == "1" else 255 for ch in row] for row in c["rows"]], dtype=np.uint8)
    m = np.pad(m, 4, constant_values=255).repeat(4, 0).repeat(4, 1)
    res = zxingcpp.read_barcodes(m, formats=zxingcpp.BarcodeFormat.QRCode)
    want = bytes.fromhex(c["data"])
    if not res or res[0].bytes != want:
        bad += 1; print("FAIL v", c["version"], "level", c["level"], "len", len(want))
    vers.add(c["version"])
print(len(cases), "cases,", bad, "failed; versions", min(vers), "-", max(vers))
