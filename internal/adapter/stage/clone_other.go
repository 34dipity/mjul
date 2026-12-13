//go:build !darwin && !linux

package stage

func cloneFile(_, _ string) (bool, error) {
	return false, nil
}
