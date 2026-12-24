//go:build !windows

package flights

import (
	"os"
	"syscall"
)

// tryLock claims a file for this process until it is closed, if no other has it.
func tryLock(f *os.File) bool {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}
