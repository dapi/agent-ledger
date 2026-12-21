//go:build darwin

package collector

import (
	"os"
	"syscall"
	"time"

	"github.com/dapi/agent-ledger/internal/store"
)

func fileStat(fi os.FileInfo) store.FileStat {
	st := store.FileStat{Size: fi.Size(), MTime: fi.ModTime()}
	if s, ok := fi.Sys().(*syscall.Stat_t); ok {
		c := time.Unix(s.Ctimespec.Unix())
		b := time.Unix(s.Birthtimespec.Unix())
		ino := int64(s.Ino)
		mode := int32(s.Mode)
		st.CTime, st.BTime, st.Inode, st.Mode = &c, &b, &ino, &mode
	}
	return st
}
