package install

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
)

// ReplaceBinary installs the executable src at dst without ever writing into dst: src is copied
// to a temporary file next to dst, made executable, synced, and renamed over dst. A process
// running the old dst (a long hive watch) keeps the old inode and runs on; the next start gets
// the new file. Writing into a running executable would fail with ETXTBSY anyway, and for the
// bash hive, read lazily by its interpreter, an in-place write would make a running watcher go
// on at a byte offset in the new text.
//
// Nothing happens when src is dst itself (through symlinks) or when dst already holds the same
// bytes with an executable mode; changed reports whether dst was replaced.
func ReplaceBinary(src, dst string) (changed bool, err error) {
	if same(src, dst) {
		return false, nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return false, err
	}
	if fi, err := os.Lstat(dst); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 == 0o111 {
		if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, data) {
			return false, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".new-*")
	if err != nil {
		return false, err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	if _, err = io.Copy(f, bytes.NewReader(data)); err == nil {
		if err = f.Chmod(0o755); err == nil {
			err = f.Sync()
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	if err = os.Rename(tmp, dst); err != nil {
		return false, err
	}
	return true, nil
}

// same reports whether a and b name the same file, symlinks followed.
func same(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(fa, fb)
}
