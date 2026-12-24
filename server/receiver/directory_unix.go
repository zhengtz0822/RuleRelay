//go:build !windows

package receiver

import "os"

func secureDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0077 != 0 {
		return &os.PathError{Op: "请将数据目录权限设置为 0700", Path: dir, Err: os.ErrPermission}
	}
	return nil
}
