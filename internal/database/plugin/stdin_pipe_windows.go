package plugin

import (
	"crypto/rand"
	"os"

	"golang.org/x/sys/windows"
)

// A canceled overlapped pipe write can report zero after delivering a prefix.
const interruptedWriteMayDeliver = true

// Windows anonymous pipes do not support deadlines. An overlapped named
// pipe gives the host a pollable write end while the child reads normally.
func pluginStdinPipe() (*os.File, *os.File, error) {
	name, err := windows.UTF16PtrFromString(`\\.\pipe\perk-plugin-` + rand.Text())
	if err != nil {
		return nil, nil, err
	}
	write, err := windows.CreateNamedPipe(name,
		windows.PIPE_ACCESS_OUTBOUND|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1, 65536, 65536, 0, nil)
	if err != nil {
		return nil, nil, err
	}
	read, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		windows.CloseHandle(write)
		return nil, nil, err
	}
	return os.NewFile(uintptr(read), "plugin-stdin-read"), os.NewFile(uintptr(write), "plugin-stdin-write"), nil
}
