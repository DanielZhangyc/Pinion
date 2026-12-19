package download

import (
	"os"
	"sync"
	"syscall"

	"github.com/ebitengine/purego"
)

// Darwin's ATTR_CMNEXT_PRIVATESIZE excludes shared clone extents. Do not
// substitute st_blocks when the filesystem cannot report private bytes.
type getattrFunc func(int32, *[6]uint32, *[4]uint64, uintptr, uint32) int32

var privateSizeReader = sync.OnceValue(func() getattrFunc {
	var f getattrFunc
	purego.RegisterLibFunc(&f, purego.RTLD_DEFAULT, "fgetattrlist")
	return f
})

func privateBytes(root *os.Root, name string, info os.FileInfo) (int64, bool) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !singleRegular(current) || !os.SameFile(info, current) {
		return 0, false
	}
	// struct attrlist: bitmapcount, common, volume, directory, file, fork.
	// Result is the length, returned attribute_set_t, then off_t private size.
	const returned = 0x80000000
	const privateSize = 0x8
	const extended = 0x20
	attrs := [6]uint32{5, returned, 0, 0, 0, privateSize}
	var result [4]uint64
	if privateSizeReader()(int32(f.Fd()), &attrs, &result, 32, extended) != 0 || uint32(result[0]) != 32 || result[2]>>32&privateSize == 0 {
		return 0, false
	}
	n := int64(result[3])
	if n < 0 || n > info.Sys().(*syscall.Stat_t).Blocks*512 {
		return 0, false
	}
	return n, true
}
