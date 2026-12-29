//go:build unix

package eventsource

import "os"

func privateWorkerFile(_ *os.File, info os.FileInfo) bool {
	return info.Mode().Perm()&0077 == 0
}
