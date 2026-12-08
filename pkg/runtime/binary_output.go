package runtime

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"syscall"
)

type binaryFile struct {
	path string
	tmp  *os.File
}

type binaryCause struct {
	cause error
}

func (e *binaryCause) Error() string { return "binary output failed" }

func (e *binaryCause) Unwrap() error { return e.cause }

func hideBinaryCause(err error) error {
	if err == nil {
		return nil
	}
	return &binaryCause{cause: err}
}

var errBinaryOutputExists = errors.New("output path exists")

func pathFreeErrno(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) && errno != 0 {
		return errno.Error()
	}
	var pe *os.PathError
	if errors.As(err, &pe) && pe.Err != nil {
		return pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) && le.Err != nil {
		return le.Err.Error()
	}
	return ""
}

func createBinaryFile(path string) (*binaryFile, error) {
	if _, err := os.Lstat(path); err == nil {
		return nil, errBinaryOutputExists
	} else if !os.IsNotExist(err) {
		return nil, hideBinaryCause(err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.part")
	if err != nil {
		return nil, hideBinaryCause(err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		name := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(name)
		return nil, hideBinaryCause(err)
	}
	return &binaryFile{path: path, tmp: tmp}, nil
}

func (f *binaryFile) abort() {
	if f == nil || f.tmp == nil {
		return
	}
	name := f.tmp.Name()
	_ = f.tmp.Close()
	_ = os.Remove(name)
	f.tmp = nil
}

func (f *binaryFile) commit() error {
	return f.commitWithLink(os.Link)
}

func (f *binaryFile) commitWithLink(link func(string, string) error) error {
	defer f.abort()
	if err := f.tmp.Sync(); err != nil {
		return hideBinaryCause(err)
	}
	if err := link(f.tmp.Name(), f.path); err != nil {
		if os.IsExist(err) {
			return errBinaryOutputExists
		}
		if !errors.Is(err, syscall.EXDEV) && !errors.Is(err, syscall.EOPNOTSUPP) && !errors.Is(err, syscall.EPERM) && !errors.Is(err, syscall.ENOSYS) {
			return hideBinaryCause(err)
		}
		if _, err := f.tmp.Seek(0, io.SeekStart); err != nil {
			return hideBinaryCause(err)
		}
		target, err := os.OpenFile(f.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if os.IsExist(err) {
				return errBinaryOutputExists
			}
			return hideBinaryCause(err)
		}
		_, copyErr := io.Copy(target, f.tmp)
		if copyErr == nil {
			copyErr = target.Sync()
		}
		closeErr := target.Close()
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			_ = os.Remove(f.path)
			return hideBinaryCause(copyErr)
		}
	}
	if goruntime.GOOS != "windows" {
		dir, err := os.Open(filepath.Dir(f.path))
		if err != nil {
			return hideBinaryCause(err)
		}
		syncErr := dir.Sync()
		closeErr := dir.Close()
		if syncErr != nil {
			return hideBinaryCause(syncErr)
		}
		if closeErr != nil {
			return hideBinaryCause(closeErr)
		}
	}
	return nil
}
