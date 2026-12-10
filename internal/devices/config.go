package devices

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/rangka-os/rangka-edge/internal/serial"
)

// Drivers.
const (
	DriverScanner = "scanner"
	DriverScale   = "scale"
)

// Connectors and triggers: the device connectors of rangka-connectors (via: device, contract 0003 §1) these drivers
// stand for, and the trigger of each read. They name the device.read payload, so the kernel can map a read to the
// installed connector's trigger.
var (
	Connectors = map[string]string{DriverScanner: "barcode_scanner", DriverScale: "weighing_scale"}
	Triggers   = map[string]string{DriverScanner: "scanner.scanned", DriverScale: "scale.weighed"}
)

// Spec is one device as configured on this computer (<dir>/devices.json or `serve --device`). Which port a scale is
// on is a fact of the outlet's PC, like the printer map: it never lives in .rk files.
type Spec struct {
	Driver   string `json:"driver"`             // scanner | scale
	Address  string `json:"address"`            // serial:/dev/ttyUSB0?baud=9600, serial:COM3?mode=9600-7E1, hid:/dev/hidraw0, tcp://host:port
	Protocol string `json:"protocol,omitempty"` // see ScannerProtocols, ScaleProtocols; default by driver and transport
	Unit     string `json:"unit,omitempty"`     // scale: the unit of a protocol that does not send one (toledo); kg by default
	PollMS   int    `json:"poll_ms,omitempty"`  // polled scale: how often to ask, 250 ms by default
	Disabled bool   `json:"disabled,omitempty"` // kept in the file, not opened
}

// Config is <dir>/devices.json.
type Config struct {
	Devices map[string]Spec `json:"devices"`
}

// Address is a parsed device address.
type Address struct {
	Kind   string // serial | hid | tcp
	Path   string // device path, or host:port for tcp
	Serial serial.Config
}

var reName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ParseAddress reads serial:<path>[?baud=&data=&parity=&stop=|?mode=9600-8N1], hid:<path> or tcp://host:port. A HID
// path is taken as written (Windows paths hold # and &).
func ParseAddress(s string) (Address, error) {
	scheme, rest, ok := strings.Cut(s, ":")
	if !ok || rest == "" {
		return Address{}, fmt.Errorf("device address %q: want serial:<port>, hid:<path> or tcp://host:port", s)
	}
	switch scheme {
	case "serial":
		path, query, _ := strings.Cut(rest, "?")
		path = strings.TrimPrefix(path, "//")
		if path == "" {
			return Address{}, fmt.Errorf("device address %q: no port", s)
		}
		q, err := url.ParseQuery(query)
		if err != nil {
			return Address{}, fmt.Errorf("device address %q: %v", s, err)
		}
		c, err := serial.FromQuery(q)
		if err != nil {
			return Address{}, fmt.Errorf("device address %q: %v", s, err)
		}
		return Address{Kind: "serial", Path: path, Serial: c}, nil
	case "hid":
		return Address{Kind: "hid", Path: rest}, nil
	case "tcp":
		hp := strings.TrimPrefix(rest, "//")
		if _, _, err := net.SplitHostPort(hp); err != nil {
			return Address{}, fmt.Errorf("device address %q: want tcp://host:port", s)
		}
		return Address{Kind: "tcp", Path: hp}, nil
	}
	return Address{}, fmt.Errorf("device address %q: unknown kind %q (serial, hid, tcp)", s, scheme)
}

// Normalize fills the protocol default and checks the spec.
func (s Spec) Normalize(name string) (Spec, Address, error) {
	if !reName.MatchString(name) {
		return s, Address{}, fmt.Errorf("device name %q: lower-case letters, digits, - and _, at most 32", name)
	}
	a, err := ParseAddress(s.Address)
	if err != nil {
		return s, a, fmt.Errorf("device %s: %v", name, err)
	}
	hid := a.Kind == "hid"
	switch s.Driver {
	case DriverScanner:
		if s.Protocol == "" {
			s.Protocol = map[bool]string{true: ProtoHIDPOS, false: ProtoLine}[hid]
		}
		if _, err := newScanDecoder(s.Protocol); err != nil {
			return s, a, fmt.Errorf("device %s: %v", name, err)
		}
	case DriverScale:
		if s.Protocol == "" {
			s.Protocol = map[bool]string{true: ProtoHIDScale, false: ProtoASCII}[hid]
		}
		if _, err := newScaleDecoder(s.Protocol, s.Unit); err != nil {
			return s, a, fmt.Errorf("device %s: %v", name, err)
		}
		if s.PollMS != 0 && (s.PollMS < 50 || s.PollMS > 10000) {
			return s, a, fmt.Errorf("device %s: poll_ms %d (50 to 10000)", name, s.PollMS)
		}
	default:
		return s, a, fmt.Errorf("device %s: driver %q (scanner or scale)", name, s.Driver)
	}
	if hid != strings.HasPrefix(s.Protocol, "hid-") {
		return s, a, fmt.Errorf("device %s: protocol %s does not go over %s", name, s.Protocol, a.Kind)
	}
	return s, a, nil
}

// ParseFlag reads a --device flag: name=driver:address[,protocol=..][,unit=..][,poll_ms=..] e.g.
// timbangan=scale:serial:/dev/ttyUSB0?baud=9600,protocol=ascii.
func ParseFlag(v string) (string, Spec, error) {
	name, rest, ok := strings.Cut(v, "=")
	if !ok {
		return "", Spec{}, fmt.Errorf("--device %q: want name=scanner|scale:<address>", v)
	}
	parts := strings.Split(rest, ",")
	driver, addr, ok := strings.Cut(parts[0], ":")
	if !ok {
		return "", Spec{}, fmt.Errorf("--device %q: want name=scanner|scale:<address>", v)
	}
	s := Spec{Driver: driver, Address: addr}
	for _, p := range parts[1:] {
		k, val, _ := strings.Cut(p, "=")
		switch k {
		case "protocol":
			s.Protocol = val
		case "unit":
			s.Unit = val
		case "poll_ms":
			if _, err := fmt.Sscanf(val, "%d", &s.PollMS); err != nil {
				return "", Spec{}, fmt.Errorf("--device %q: poll_ms %q", v, val)
			}
		default:
			return "", Spec{}, fmt.Errorf("--device %q: unknown option %q (protocol, unit, poll_ms)", v, k)
		}
	}
	if _, _, err := s.Normalize(name); err != nil {
		return "", Spec{}, err
	}
	return name, s, nil
}

// Names lists the enabled devices in order.
func (c Config) Names() []string {
	var out []string
	for n, s := range c.Devices {
		if !s.Disabled {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}
