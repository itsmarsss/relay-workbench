// Package upkeep keeps Relay's state small as it grows. It only stores the same history in less
// space: nothing is deleted or expired.
package upkeep

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"relay.local/relay/internal/storage"
	"relay.local/relay/internal/store"
)

const (
	firstRun = time.Minute
	interval = 30 * time.Minute
	// settled is how long an attempt's output stays as the agent wrote it.
	settled = 24 * time.Hour
	// Smaller files take a disk block either way.
	smallestOutput = 8 * 1024
)

type Upkeep struct {
	Store *store.Store
	Busy  func() bool // whether agents, chats or terminals are working
}

// Loop runs until the context ends. A failed pass is logged and tried again at the next one.
func (u *Upkeep) Loop(ctx context.Context) {
	wait := firstRun
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = interval
		if err := u.Run(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("Storage upkeep: %v", err)
		}
	}
}

// Run packs older events, compresses the output files of older attempts and, when nothing is
// working, returns the database's unused space to the disk.
func (u *Upkeep) Run(ctx context.Context, now time.Time) error {
	moved, err := u.Store.CompactEvents(ctx)
	if moved > 0 {
		log.Printf("Storage upkeep: compressed %d older events", moved)
	}
	if err != nil {
		return err
	}
	root, err := u.Store.OwnedRoot()
	if err != nil {
		return err
	}
	return errors.Join(compressOutputs(ctx, filepath.Join(root, "artifacts"), now.Add(-settled)), u.reclaim(ctx, root))
}

func (u *Upkeep) reclaim(ctx context.Context, root string) error {
	used, unused, err := u.Store.Reclaimable()
	if err != nil || unused == 0 || u.Busy != nil && u.Busy() {
		return err
	}
	space, err := storage.ProbeWithTimeout(ctx, root, 2*time.Second, storage.Filesystem)
	if err != nil {
		return err
	}
	// The rewrite needs up to twice the bytes in use. Leave as much again for everything else.
	if space.AvailableBytes < 4*uint64(used) {
		return nil
	}
	started := time.Now()
	if err = u.Store.Reclaim(); err != nil {
		return err
	}
	log.Printf("Storage upkeep: returned %d MB to the disk in %s", unused/1_000_000, time.Since(started).Round(time.Millisecond))
	return nil
}

// compressOutputs gzips the raw output of attempts last written before the cutoff. The files are
// evidence for a person to open. Relay itself reads the events.
func compressOutputs(ctx context.Context, artifacts string, cutoff time.Time) error {
	tasks, err := os.ReadDir(artifacts)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failed error
	for _, task := range tasks {
		if !task.IsDir() {
			continue
		}
		attempts, err := os.ReadDir(filepath.Join(artifacts, task.Name()))
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		for _, attempt := range attempts {
			if !attempt.IsDir() {
				continue
			}
			for _, name := range []string{"stdout.jsonl", "restate-stdout.jsonl"} {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				path := filepath.Join(artifacts, task.Name(), attempt.Name(), name)
				info, err := os.Lstat(path)
				if err != nil || !info.Mode().IsRegular() || info.Size() < smallestOutput || info.ModTime().After(cutoff) {
					continue
				}
				started := time.Now()
				if err = compressFile(path, info); err != nil {
					failed = errors.Join(failed, err)
				}
				select {
				case <-ctx.Done():
				case <-time.After(time.Since(started)):
				}
			}
		}
	}
	return failed
}

// compressFile replaces path with path.gz once the compressed copy is on disk and reads back the
// same. An interrupted run leaves the original, and the next one starts over.
func compressFile(path string, info os.FileInfo) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	output, err := os.CreateTemp(filepath.Dir(path), ".compress-*")
	if err != nil {
		return err
	}
	defer os.Remove(output.Name())
	defer output.Close()
	w := gzip.NewWriter(output)
	w.Name, w.ModTime = filepath.Base(path), info.ModTime()
	if _, err = w.Write(content); err == nil {
		err = errors.Join(w.Close(), output.Sync())
	}
	if err != nil {
		return err
	}
	if _, err = output.Seek(0, io.SeekStart); err != nil {
		return err
	}
	r, err := gzip.NewReader(output)
	if err != nil {
		return err
	}
	written, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if !bytes.Equal(written, content) {
		return errors.New("compressed output does not match " + path)
	}
	if err = os.Chtimes(output.Name(), info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	if err = os.Rename(output.Name(), path+".gz"); err != nil {
		return err
	}
	return os.Remove(path)
}
