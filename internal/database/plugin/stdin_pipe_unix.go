//go:build !windows

package plugin

import "os"

const interruptedWriteMayDeliver = false

func pluginStdinPipe() (*os.File, *os.File, error) {
	return os.Pipe()
}
