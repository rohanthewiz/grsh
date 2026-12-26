package journal

import "syscall"

// readBootID is a name for the time since the machine was started, or "" if there is
// none. If it is another one than a crashed run has, the power may have failed,
// and with SyncEverySecond (createDB) the last second of the run is lost.
func readBootID() string {
	id, _ := syscall.Sysctl("kern.bootsessionuuid")
	return id
}
