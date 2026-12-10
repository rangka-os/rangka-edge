package devices

import (
	"io"
	"net"
	"os"
	"time"

	"github.com/rangka-os/rangka-edge/internal/serial"
)

// Conn is an open device. For a HID device one Read returns one input report.
type Conn = io.ReadWriteCloser

// Open opens a device address on this computer.
func Open(a Address) (Conn, error) {
	switch a.Kind {
	case "serial":
		return serial.Open(a.Path, a.Serial)
	case "hid":
		// Linux /dev/hidrawN, Windows \\?\hid#vid_...: both give one input report per read (with the report ID
		// first when the device numbers its reports)
		return os.OpenFile(a.Path, os.O_RDWR, 0)
	case "tcp":
		return net.DialTimeout("tcp", a.Path, 5*time.Second)
	}
	return nil, os.ErrInvalid
}
