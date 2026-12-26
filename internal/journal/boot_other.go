//go:build !darwin

package journal

import (
	"os"
	"strings"
)

// readBootID is as in boot_darwin.go. Where there is no such file, a power cut looks
// like any other crash.
func readBootID() string {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b))
}
