package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	// ErrNotFile means the path names a directory.
	ErrNotFile = errors.New("path is not a file")
	// ErrUnsafePath means the path is not a plain relative path to follow.
	ErrUnsafePath = errors.New("path leaves the repository or uses a symlink")
)

// HashFile digests one small regular file under root. The name must be a clean,
// slash separated relative path. No symlink below root is followed, even if one
// appears between the check and the read. A missing file is fs.ErrNotExist.
func HashFile(root, name string, max int64) (string, int64, error) {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") {
		return "", 0, ErrUnsafePath
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", 0, err
	}
	// The read below is what keeps this safe. This pass only explains a refusal.
	parts := strings.Split(name, "/")
	path := root
	for index, part := range parts {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, syscall.ENOTDIR) {
			return "", 0, fs.ErrNotExist
		} else if err != nil {
			return "", 0, err
		}
		last := index == len(parts)-1
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			return "", 0, ErrUnsafePath
		case !last && !info.IsDir():
			return "", 0, fs.ErrNotExist
		case last && info.IsDir():
			return "", 0, ErrNotFile
		}
	}
	data, _, err := readBoundedFile(root, name, max)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), int64(len(data)), nil
}
