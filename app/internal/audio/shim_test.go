package audio

import "unsafe"

// libcshim 用 uintptr 表示 C 指標；經由 *unsafe.Pointer 轉換，go vet 才不會誤判。
func int16At(p uintptr, n int) []int16 {
	return unsafe.Slice((*int16)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), n)
}

func bytesAt(p uintptr, n int) []byte {
	return unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), n)
}
