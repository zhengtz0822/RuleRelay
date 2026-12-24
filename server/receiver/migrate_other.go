//go:build !windows

package receiver

import "errors"

func unseal(string) (string, error) {
	return "", errors.New("请先在原 Windows 账户下迁移，再复制停止后的接收端数据目录")
}
