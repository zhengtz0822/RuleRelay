package receiver

import (
	"encoding/base64"
	"errors"
	"golang.org/x/sys/windows"
	"unsafe"
)

func unseal(value string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", err
	}
	if len(b) == 0 {
		return "", errors.New("empty DPAPI data")
	}
	src := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var dst windows.DataBlob
	if err = windows.CryptUnprotectData(&src, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &dst); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(dst.Data)))
	raw := unsafe.Slice(dst.Data, dst.Size)
	defer clear(raw)
	return string(raw), nil
}
