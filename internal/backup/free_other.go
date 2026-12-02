//go:build !(linux || darwin || freebsd)

package backup

import "errors"

func freeSpace(string) (uint64, error) {
	return 0, errors.New("free space isn't checked on this system")
}
