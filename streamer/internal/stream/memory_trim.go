package stream

/*
#include <malloc.h>
*/
import "C"

func trimProcessMemory() {
	C.malloc_trim(0)
}
