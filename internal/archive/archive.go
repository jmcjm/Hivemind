// Package archive packs swarm directories into .tar.gz files before they are removed: reports
// and read mail are evidence.
package archive

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// TarGz writes out as a gzip-compressed tar of the given paths, each relative to dir, the way
// `tar -czf out -C dir names...` does: directories recursively, symbolic links as links, file
// modes and modification times kept. Other file types (sockets, fifos) are skipped. On failure
// the partial out is removed.
func TarGz(out, dir string, names ...string) (err error) {
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(out)
		}
	}()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, n := range names {
		if err := filepath.WalkDir(filepath.Join(dir, n), func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			return add(tw, dir, p, d)
		}); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func add(tw *tar.Writer, dir, p string, d fs.DirEntry) error {
	fi, err := d.Info()
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return err
	}
	link := ""
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		if link, err = os.Readlink(p); err != nil {
			return err
		}
	case fi.Mode().IsRegular(), fi.IsDir():
	default:
		return nil
	}
	h, err := tar.FileInfoHeader(fi, link)
	if err != nil {
		return err
	}
	h.Name = filepath.ToSlash(rel)
	if fi.IsDir() {
		h.Name += "/"
	}
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	src, err := os.Open(p)
	if err != nil {
		return err
	}
	defer src.Close()
	if n, err := io.Copy(tw, src); err != nil {
		return err
	} else if n != fi.Size() {
		return fmt.Errorf("%s changed size while being archived", p)
	}
	return nil
}
