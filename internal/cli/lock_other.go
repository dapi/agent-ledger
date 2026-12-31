//go:build !darwin && !linux

package cli

import "errors"

func lockCollector() (func(), error) {
	return nil, errors.New("exclusive collection is supported on macOS and Linux")
}
