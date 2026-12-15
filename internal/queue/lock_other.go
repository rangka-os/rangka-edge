//go:build !unix && !windows

package queue

import "os"

const lockSupported = false

// lockFile is a no-op where neither flock nor LockFileEx is available (plan9, wasm).
func lockFile(*os.File) error { return nil }
