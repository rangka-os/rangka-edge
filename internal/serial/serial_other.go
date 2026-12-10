//go:build !darwin && !linux && !windows

package serial

func open(string, Config) (Port, error) { return nil, ErrUnsupported }
