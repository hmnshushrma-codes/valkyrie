package server

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var sizeofSA = unsafe.Sizeof(windows.SecurityAttributes{})
