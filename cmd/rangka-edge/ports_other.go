//go:build !windows

package main

// portGlobs are where Linux and macOS put serial and HID devices.
var portGlobs = []string{"/dev/serial/by-id/*", "/dev/ttyUSB*", "/dev/ttyACM*", "/dev/ttyS[0-3]", "/dev/rfcomm*",
	"/dev/hidraw*", "/dev/cu.usbserial*", "/dev/cu.usbmodem*", "/dev/cu.SLAB*", "/dev/cu.wchusbserial*"}

func windowsPorts() []string { return nil }
