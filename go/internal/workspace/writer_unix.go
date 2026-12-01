//go:build darwin || linux

package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// lockWriter takes an exclusive, non-blocking OS lock on the file at path, creating it (and a
// missing parent directory) owner-only. The holder's process and owner are written into the file so
// a process that finds it held can say who has it.
func lockWriter(path, owner string) (*os.File, error) {
	parent := filepath.Dir(path)
	if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if info, err := os.Lstat(parent); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("invalid lock directory")
	}
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	fail := func(err error) (*os.File, error) { file.Close(); return nil, err }
	if err = verifyWriter(file); err != nil {
		return fail(err)
	}
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = heldBy(file)
		}
		return fail(err)
	}
	if err = verifyWriter(file); err != nil {
		return fail(err)
	}
	data, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "taskId": owner})
	if err = file.Truncate(0); err != nil {
		return fail(err)
	}
	if _, err = file.WriteAt(data, 0); err != nil {
		return fail(err)
	}
	return file, nil
}

// heldBy reads who holds a lock another process has.
func heldBy(file *os.File) error {
	buffer := make([]byte, 512)
	n, _ := file.ReadAt(buffer, 0)
	var holder struct {
		PID    int    `json:"pid"`
		TaskID string `json:"taskId"`
	}
	_ = json.Unmarshal(buffer[:n], &holder)
	return &HeldError{Owner: holder.TaskID, PID: holder.PID}
}

func verifyWriter(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	path, err := os.Lstat(file.Name())
	if err != nil {
		return ErrInvalidLease
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || stat.Nlink != 1 || stat.Uid != uint32(os.Getuid()) || path.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, path) {
		return ErrInvalidLease
	}
	return nil
}
