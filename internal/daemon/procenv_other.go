//go:build !linux

package daemon

// procEnvSet is not implemented here (no /proc): the process ancestry check
// is the only session test of the hc listener on this platform.
func procEnvSet(int, string) bool { return false }

// procEnvValue is not implemented here (no /proc).
func procEnvValue(int, string) string { return "" }

// descendants is not implemented here: only pid itself.
func descendants(pid, _ int) []int { return []int{pid} }

// procChildren is not implemented here (no /proc).
func procChildren() map[int][]int { return nil }

// descendantsIn is not implemented here: only pid itself.
func descendantsIn(_ map[int][]int, pid, _ int) []int { return []int{pid} }

// procEnvValues is not implemented here (no /proc).
func procEnvValues(int, []string) map[string]string { return nil }
