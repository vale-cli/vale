package system

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// maxUnarchived bounds what an archive may expand to, so that a small one
// cannot ask for an unbounded write.
var maxUnarchived int64 = 10 << 30

// Unarchive extracts a ZIP archive to a destination directory.
func Unarchive(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()

	if err = Mkdir(dest); err != nil {
		return err
	}

	left := maxUnarchived
	for _, file := range r.File {
		if err = extract(file, dest, &left); err != nil {
			return err
		}
	}

	return nil
}

// extract writes one archived file into dest.
//
// This is its own function so that the handles it opens are closed as it
// returns, rather than accumulating until the whole archive has been read --
// and so that closing the written file can report a failure. A write is not
// necessarily on the disk until the handle is closed, so discarding that error
// discards the only sign that the file is incomplete.
//
// left is what the archive may still write, and an entry that needs more
// is an error. A file is written as a plain one, whatever mode it names.
func extract(file *zip.File, dest string, left *int64) (err error) {
	destPath := filepath.Join(dest, filepath.Clean(file.Name))
	if !strings.HasPrefix(destPath, filepath.Clean(dest)+string(os.PathSeparator)) {
		return fmt.Errorf("invalid file path: %s", file.Name)
	}

	// A `.git` is never a package's to bring.
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(file.Name)), "/") {
		if IsGitDir(part) {
			return nil
		}
	}

	if file.FileInfo().IsDir() {
		return Mkdir(destPath)
	}
	if err = Mkdir(filepath.Dir(destPath)); err != nil {
		return err
	}

	srcFile, err := file.Open()
	if err != nil {
		return err
	}
	defer srcFile.Close() //nolint:errcheck // read-only; nothing to lose on close

	dstFile, err := os.OpenFile(
		destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		// Reported only when nothing has already gone wrong, so that the first
		// failure is the one the caller sees.
		if cerr := dstFile.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	n, err := io.Copy(dstFile, io.LimitReader(srcFile, *left+1))
	if *left -= n; err == nil && *left < 0 {
		err = fmt.Errorf("the archive expands to more than %d GiB", maxUnarchived>>30)
	}

	return err
}
