package backup

import (
	"archive/tar"
	"syscall"
)

// mknod = tarfile.makefifo / makedev (FIFO, thiết bị ký tự / khối).
func mknod(target string, h *tar.Header) error {
	mode := uint32(h.Mode & 0o7777)
	switch h.Typeflag {
	case tar.TypeFifo:
		return syscall.Mkfifo(target, mode)
	case tar.TypeChar:
		return syscall.Mknod(target, mode|syscall.S_IFCHR, int(mkdev(h.Devmajor, h.Devminor)))
	case tar.TypeBlock:
		return syscall.Mknod(target, mode|syscall.S_IFBLK, int(mkdev(h.Devmajor, h.Devminor)))
	}
	return nil // kiểu lạ: tarfile coi như file thường rỗng — bỏ qua
}

func mkdev(major, minor int64) uint64 {
	return uint64(minor&0xff) | uint64(major&0xfff)<<8 | uint64(minor&^0xff)<<12 | uint64(major&^0xfff)<<32
}
