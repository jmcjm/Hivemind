// Package archive packs swarm directories into .tar.gz files before they are removed: reports
// and read mail are evidence.
package archive

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// TarGz writes out as a gzip-compressed tar of the given paths, each relative to dir, the way
// `tar -czf out -C dir names...` does: directories recursively, symbolic links as links, file
// modes and modification times kept. Other file types (sockets, fifos) are skipped.
//
// The archive is written to a temporary file next to out and published with a hard link, which
// never replaces anything: when out already exists TarGz fails with an error matching
// fs.ErrExist and the existing file is untouched. On any failure nothing is left behind.
func TarGz(out, dir string, names ...string) error {
	tmp, err := pack(out, dir, names)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Link(tmp, out)
}

// TarGzUnique is TarGz to base.tar.gz, or base-2.tar.gz, base-3.tar.gz, … when that name is
// taken, also by another process publishing at the same moment. It returns the path written.
func TarGzUnique(base, dir string, names ...string) (string, error) {
	tmp, err := pack(base+".tar.gz", dir, names)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	for i := 1; i <= 1000; i++ {
		out := base + ".tar.gz"
		if i > 1 {
			out = fmt.Sprintf("%s-%d.tar.gz", base, i)
		}
		err := os.Link(tmp, out)
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free archive name for %s", base)
}

// pack writes the archive to a new temporary file next to out and returns its path.
func pack(out, dir string, names []string) (_ string, err error) {
	f, err := tmpfile.Create(filepath.Dir(out), "."+filepath.Base(out)+".")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(tmp)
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
			return "", err
		}
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	// tmpfile creates 0600; an archive is as readable as the files the bash tar wrote.
	return tmp, f.Chmod(0o644)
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
