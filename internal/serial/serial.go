// Package serial opens a serial port (RS-232, USB-serial, Bluetooth SPP) with a line setting: baud rate, data bits,
// parity and stop bits. Scales and serial barcode scanners need the setting their manual names (9600 8N1 is the most
// common, CAS and Toledo scales also ship 2400 or 4800 7E1); a printer port (package transport) keeps the OS default.
//
// Paths: /dev/ttyUSB0, /dev/ttyACM0, /dev/serial/by-id/... (Linux), /dev/cu.usbserial-1 (macOS), COM3 (Windows; COM10
// and up are opened as \\.\COM10).
package serial

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

// Config is a line setting.
type Config struct {
	Baud     int  // 9600 when zero
	DataBits int  // 8 when zero; 7 or 8
	Parity   byte // 'N' (default), 'E' or 'O'
	StopBits int  // 1 when zero; 1 or 2
}

// Default is 9600 8N1.
var Default = Config{Baud: 9600, DataBits: 8, Parity: 'N', StopBits: 1}

// Bauds are the rates every supported OS can set.
var Bauds = []int{1200, 2400, 4800, 9600, 19200, 38400, 57600, 115200}

// ErrUnsupported means this OS has no serial support in rangka-edge.
var ErrUnsupported = errors.New("serial: not supported on this OS")

// Port is an open serial port. Read blocks until bytes arrive; on some systems a read that waited without bytes
// answers 0, io.EOF, which callers treat as idle, not as the end of the device.
type Port interface {
	io.ReadWriteCloser
}

func (c Config) withDefaults() Config {
	if c.Baud == 0 {
		c.Baud = Default.Baud
	}
	if c.DataBits == 0 {
		c.DataBits = Default.DataBits
	}
	if c.Parity == 0 {
		c.Parity = Default.Parity
	}
	if c.StopBits == 0 {
		c.StopBits = Default.StopBits
	}
	return c
}

// Validate refuses a setting the drivers below cannot apply.
func (c Config) Validate() error {
	c = c.withDefaults()
	ok := false
	for _, b := range Bauds {
		ok = ok || b == c.Baud
	}
	if !ok {
		return fmt.Errorf("serial: baud %d not supported (one of %v)", c.Baud, Bauds)
	}
	if c.DataBits != 7 && c.DataBits != 8 {
		return fmt.Errorf("serial: data bits %d (7 or 8)", c.DataBits)
	}
	if c.Parity != 'N' && c.Parity != 'E' && c.Parity != 'O' {
		return fmt.Errorf("serial: parity %q (N, E or O)", c.Parity)
	}
	if c.StopBits != 1 && c.StopBits != 2 {
		return fmt.Errorf("serial: stop bits %d (1 or 2)", c.StopBits)
	}
	return nil
}

func (c Config) String() string {
	c = c.withDefaults()
	return fmt.Sprintf("%d %d%c%d", c.Baud, c.DataBits, c.Parity, c.StopBits)
}

// FromQuery reads baud, data, parity (none|even|odd or N|E|O) and stop from an address query; missing keys keep
// the defaults (9600 8N1). A short form "mode=9600-7E1" (or 9600,7,E,1) is read too.
func FromQuery(q url.Values) (Config, error) {
	c := Default
	if m := q.Get("mode"); m != "" {
		f := strings.FieldsFunc(m, func(r rune) bool { return r == '-' || r == ',' || r == ' ' })
		if len(f) == 2 && len(f[1]) == 3 { // 9600-8N1
			f = []string{f[0], f[1][:1], f[1][1:2], f[1][2:]}
		}
		if len(f) != 4 {
			return c, fmt.Errorf("serial: mode %q: want e.g. 9600-8N1", m)
		}
		q = url.Values{"baud": {f[0]}, "data": {f[1]}, "parity": {f[2]}, "stop": {f[3]}}
	}
	num := func(k string, dst *int) error {
		if v := q.Get(k); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("serial: %s %q is not a number", k, v)
			}
			*dst = n
		}
		return nil
	}
	if err := num("baud", &c.Baud); err != nil {
		return c, err
	}
	if err := num("data", &c.DataBits); err != nil {
		return c, err
	}
	if err := num("stop", &c.StopBits); err != nil {
		return c, err
	}
	switch strings.ToLower(q.Get("parity")) {
	case "", "n", "none":
	case "e", "even":
		c.Parity = 'E'
	case "o", "odd":
		c.Parity = 'O'
	default:
		return c, fmt.Errorf("serial: parity %q (none, even or odd)", q.Get("parity"))
	}
	return c, c.Validate()
}

// Open opens path with the setting c (defaults filled in).
func Open(path string, c Config) (Port, error) {
	c = c.withDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return open(path, c)
}
