//go:build !windows

package main

import "errors"

var errServiceUnsupported = errors.New("the service command is for Windows; on Linux run serve under systemd and on macOS under launchd (see README)")

func installService(string, string, []string) error { return errServiceUnsupported }
func uninstallService(string) error                 { return errServiceUnsupported }
func startService(string) error                     { return errServiceUnsupported }
func stopService(string) error                      { return errServiceUnsupported }
func serviceStatus(string) (string, error)          { return "", errServiceUnsupported }

// runAsService reports false: only Windows starts the agent as a service.
func runAsService([]string) (int, bool) { return 0, false }
