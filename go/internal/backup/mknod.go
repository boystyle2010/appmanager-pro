package backup

import (
	"archive/tar"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// mknod = tarfile.makefifo / makedev (FIFO, thiết bị ký tự / khối).
func mknod(target string, h *tar.Header) error {
	mode := uint32(h.Mode & 0o7777)
	switch h.Typeflag {
	case tar.TypeFifo:
		return unix.Mkfifo(target, mode)
	case tar.TypeChar:
		return unix.Mknod(target, mode|unix.S_IFCHR, int(mkdev(h.Devmajor, h.Devminor)))
	case tar.TypeBlock:
		return unix.Mknod(target, mode|unix.S_IFBLK, int(mkdev(h.Devmajor, h.Devminor)))
	}
	return nil // kiểu lạ: tarfile coi như file thường rỗng — bỏ qua
}

// mknodIn tạo thiết bị trong dest mà không đi theo symlink thoát ra ngoài.
func mknodIn(root *os.Root, name string, h *tar.Header) error {
	dir, base := filepath.Split(name)
	for len(dir) > 0 && (dir[len(dir)-1] == '/' || dir[len(dir)-1] == filepath.Separator) {
		dir = dir[:len(dir)-1]
	}
	if dir == "" {
		dir = "."
	}
	d, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	mode := uint32(h.Mode & 0o7777)
	switch h.Typeflag {
	case tar.TypeFifo:
		return unix.Mkfifoat(int(d.Fd()), base, mode)
	case tar.TypeChar:
		return unix.Mknodat(int(d.Fd()), base, mode|unix.S_IFCHR, int(mkdev(h.Devmajor, h.Devminor)))
	case tar.TypeBlock:
		return unix.Mknodat(int(d.Fd()), base, mode|unix.S_IFBLK, int(mkdev(h.Devmajor, h.Devminor)))
	}
	return nil
}

func mkdev(major, minor int64) uint64 {
	return uint64(minor&0xff) | uint64(major&0xfff)<<8 | uint64(minor&^0xff)<<12 | uint64(major&^0xfff)<<32
}
