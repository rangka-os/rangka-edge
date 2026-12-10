//go:build linux && !(386 || amd64 || arm)

package serial

import "syscall"

const tcflsh = syscall.TCFLSH
