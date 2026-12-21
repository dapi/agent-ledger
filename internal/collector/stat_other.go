//go:build !darwin && !linux

package collector

import (
	"os"

	"github.com/dapi/agent-ledger/internal/store"
)

func fileStat(fi os.FileInfo) store.FileStat {
	return store.FileStat{Size: fi.Size(), MTime: fi.ModTime()}
}
