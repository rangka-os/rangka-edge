//go:build windows

package serial

import (
	"fmt"
	"os"
	"regexp"
	"syscall"
	"unsafe"
)

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procGetCommState    = kernel32.NewProc("GetCommState")
	procSetCommState    = kernel32.NewProc("SetCommState")
	procSetCommTimeouts = kernel32.NewProc("SetCommTimeouts")
	procPurgeComm       = kernel32.NewProc("PurgeComm")
)

// dcb is the Win32 DCB structure.
type dcb struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

type commTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

const (
	fBinary        = 1 << 0
	fParity        = 1 << 1
	dtrControlOn   = 1 << 4  // DTR_CONTROL_ENABLE
	rtsControlOn   = 1 << 12 // RTS_CONTROL_ENABLE
	maxDword       = 0xFFFFFFFF
	purgeRxClear   = 0x0008
	purgeRxAbort   = 0x0002
	noParity       = 0
	oddParity      = 1
	evenParity     = 2
	oneStopBit     = 0
	twoStopBits    = 2
	readWaitMillis = 100
)

var comN = regexp.MustCompile(`(?i)^COM[0-9]+$`)

// open opens a COM port with the line setting, no flow control, DTR and RTS on (many USB-serial scales are powered
// or woken by DTR), and reads that return after 100 ms without bytes.
func open(path string, c Config) (Port, error) {
	if comN.MatchString(path) {
		path = `\\.\` + path
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := configure(syscall.Handle(f.Fd()), c); err != nil {
		f.Close()
		return nil, fmt.Errorf("serial %s: %w", path, err)
	}
	return f, nil
}

func call(p *syscall.LazyProc, args ...uintptr) error {
	r, _, e := p.Call(args...)
	if r == 0 {
		return e
	}
	return nil
}

func configure(h syscall.Handle, c Config) error {
	var d dcb
	d.DCBlength = uint32(unsafe.Sizeof(d))
	if err := call(procGetCommState, uintptr(h), uintptr(unsafe.Pointer(&d))); err != nil {
		return fmt.Errorf("not a serial port: %w", err)
	}
	d.BaudRate = uint32(c.Baud)
	d.Flags = fBinary | dtrControlOn | rtsControlOn
	d.ByteSize = byte(c.DataBits)
	switch c.Parity {
	case 'E':
		d.Parity = evenParity
		d.Flags |= fParity
	case 'O':
		d.Parity = oddParity
		d.Flags |= fParity
	default:
		d.Parity = noParity
	}
	d.StopBits = oneStopBit
	if c.StopBits == 2 {
		d.StopBits = twoStopBits
	}
	if err := call(procSetCommState, uintptr(h), uintptr(unsafe.Pointer(&d))); err != nil {
		return err
	}
	t := commTimeouts{ReadIntervalTimeout: maxDword, ReadTotalTimeoutMultiplier: maxDword,
		ReadTotalTimeoutConstant: readWaitMillis, WriteTotalTimeoutConstant: 2000}
	if err := call(procSetCommTimeouts, uintptr(h), uintptr(unsafe.Pointer(&t))); err != nil {
		return err
	}
	return call(procPurgeComm, uintptr(h), purgeRxClear|purgeRxAbort)
}
