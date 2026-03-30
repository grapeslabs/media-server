//go:build linux && cgo

package stream

/*
#include <malloc.h>
*/
import "C"

func trimProcessMemory() {
	C.malloc_trim(0)
}
