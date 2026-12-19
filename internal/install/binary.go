package install

import (
	"bytes"
	"fmt"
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

// Symlink makes link a symlink to target, replacing whatever link is (a file, an older link) by
// rename, so there is no moment without a link. changed reports whether link was replaced.
func Symlink(target, link string) (changed bool, err error) {
	if cur, err := os.Readlink(link); err == nil && cur == target {
		return false, nil
	}
	if fi, err := os.Lstat(link); err == nil && fi.IsDir() {
		return false, fmt.Errorf("%s is a directory", link)
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return false, err
	}
	tmp := fmt.Sprintf("%s.new-%d", link, os.Getpid())
	os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, link); err != nil {
		os.Remove(tmp)
		return false, err
	}
	return true, nil
}
