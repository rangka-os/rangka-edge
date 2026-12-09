//go:build linux && !(386 || amd64 || arm)

package transport

import "syscall"

const tcflsh = syscall.TCFLSH
