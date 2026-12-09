package printdoc

import (
	"fmt"

	"github.com/rangka-os/rangka-edge/internal/escpos"
)

// SampleQRIS is the QRIS payload a test page prints when it is given none: a dynamic merchant-presented QR in the
// EMVCo frame QRIS uses (Rp 30.000, bill STRK-TES-0001) with a valid CRC, for a made-up merchant "RANGKA TES". A
// phone's camera or any QR reader decodes it to this exact text; a payment app refuses it, as the merchant does not
// exist. To check that a payment app reads the code, print the outlet's own QRIS instead.
var SampleQRIS = WithCRC(tlv("00", "01") + tlv("01", "12") +
	tlv("26", tlv("00", "ID.CO.RANGKA.WWW")+tlv("01", "936000000000000001")+tlv("03", "UMI")) +
	tlv("51", tlv("00", "ID.CO.QRIS.WWW")+tlv("03", "UMI")) +
	tlv("52", "5812") + tlv("53", "360") + tlv("54", "30000") + tlv("58", "ID") + tlv("59", "RANGKA TES") +
	tlv("60", "BANDUNG") + tlv("61", "40115") + tlv("62", tlv("01", "STRK-TES-0001")+tlv("07", "K1")))

// tlv is one EMVCo object: the tag, the value's length in two digits, the value (at most 99 characters).
func tlv(tag, value string) string { return fmt.Sprintf("%s%02d%s", tag, len(value), value) }

// WithCRC appends the EMVCo CRC object to a payload: "6304" and the CRC-16/CCITT-FALSE of everything before its four
// hex digits ("6304" included), in upper-case hex.
func WithCRC(payload string) string {
	s := payload + "6304"
	crc := uint16(0xFFFF)
	for i := 0; i < len(s); i++ {
		crc ^= uint16(s[i]) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return fmt.Sprintf("%s%04X", s, crc)
}

// TestPage is the page an installer prints to set up a printer: the logo and code page of o, the same QR code twice
// (the printer's own command, then drawn as an image) and what to put in printers.json for the one that scans. qr is
// the payload, SampleQRIS when empty. printedAt is shown as given ("2026-12-09 14.05").
func TestPage(cols int, o Options, qr, printedAt string) ([]byte, error) {
	if qr == "" {
		qr = SampleQRIS
	}
	if !escpos.QRFits(qr) {
		return nil, fmt.Errorf("qr: %d bytes is more than a QR code holds", len(qr))
	}
	b, err := start(cols, o)
	if err != nil {
		return nil, err
	}
	if o.Logo != nil {
		b.Image(o.Logo, b.Dots()/2)
	}
	paper := "80 mm"
	if b.Dots() < escpos.Cols80*12 {
		paper = "58 mm"
	}
	b.Align(escpos.Center).Bold(true).Size(true, false).Line("TES PRINTER").Size(false, false).Bold(false)
	b.Line("rangka-edge")
	if printedAt != "" {
		b.Line(printedAt)
	}
	b.Align(escpos.Left).Rule('-')
	b.Pair("Kertas", fmt.Sprintf("%s, %d kolom", paper, b.Cols()))
	page := "tidak ada (ASCII)"
	if o.CodePage != "" {
		page = fmt.Sprintf("%s, ESC t %d", o.CodePage, o.CodePageN)
	}
	b.Line("Code page: " + page)
	b.Line("Crème brûlée, jalapeño, café")
	b.Line("ABCDEFGHIJKLMNOPQRSTUVWXYZ 0123456789")
	b.Rule('-')
	short := qr
	if len(short) > 8 {
		short = "..." + qr[len(qr)-8:]
	}
	b.Line(fmt.Sprintf("Pindai dua QR di bawah. Keduanya harus terbaca sama: %d karakter, berakhir %s.", len(qr), short))
	b.Align(escpos.Center).Bold(true).Line("QR 1: perintah printer").Bold(false)
	b.QR(qr)
	b.Align(escpos.Center).Bold(true).Line("QR 2: gambar").Bold(false)
	b.QRImage(qr)
	b.Align(escpos.Left).Rule('-')
	for _, l := range []string{
		`QR 1 terbaca: "qr": "native" (bawaan).`,
		`Hanya QR 2 terbaca: "qr": "image".`,
		`Huruf beraksen rusak: hapus "code_page" atau coba nomor ESC t lain.`,
	} {
		b.Line(l)
	}
	b.Line("Atur di printers.json, lalu cetak tes ini lagi.")
	b.Feed(3).Cut()
	return b.Bytes(), nil
}
