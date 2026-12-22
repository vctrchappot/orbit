//go:build darwin || linux

package metrics

import "syscall"

// diskUsage reports total and used bytes for the filesystem containing path.
// Used is computed against blocks available to unprivileged users, matching `df`.
func diskUsage(path string) (total, used int64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	bsize := int64(st.Bsize)
	total = int64(st.Blocks) * bsize
	avail := int64(st.Bavail) * bsize
	used = total - avail
	if total <= 0 || used < 0 {
		return 0, 0, false
	}
	return total, used, true
}
