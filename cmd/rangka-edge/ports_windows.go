//go:build windows

package main

import (
	"fmt"
	"os"
)

var portGlobs []string

// windowsPorts tries COM1 to COM64: a port that exists answers anything but "not found" (it may be in use).
func windowsPorts() []string {
	var out []string
	for i := 1; i <= 64; i++ {
		name := fmt.Sprintf("COM%d", i)
		f, err := os.OpenFile(`\\.\`+name, os.O_RDWR, 0)
		if err == nil {
			f.Close()
			out = append(out, "serial:"+name)
			continue
		}
		if !os.IsNotExist(err) {
			out = append(out, "serial:"+name+" (in use)")
		}
	}
	return out
}
