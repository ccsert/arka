package scanner

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

var errDisk = errors.New("scanner workspace is at its disk limit")

type disk struct {
	mu       sync.Mutex
	reserved int64
	cfg      Config
}

func (d *disk) snapshot() (free, used, reserved int64, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	free, err = diskFree(d.cfg.WorkDir)
	if err != nil {
		return
	}
	used, err = directoryBytes(d.cfg.WorkDir)
	return free, used, d.reserved, err
}

func (d *disk) reserve() (func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	free, err := diskFree(d.cfg.WorkDir)
	if err != nil {
		return nil, errors.Join(errDisk, err)
	}
	used, err := directoryBytes(d.cfg.WorkDir)
	if err != nil {
		return nil, errors.Join(errDisk, err)
	}
	committed := max(used, d.reserved) + d.cfg.MaxWorkspace
	if committed > d.cfg.DiskQuota || free < d.cfg.MinFree+d.reserved+d.cfg.MaxWorkspace {
		return nil, errDisk
	}
	d.reserved += d.cfg.MaxWorkspace
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.reserved -= d.cfg.MaxWorkspace
	}, nil
}

func diskFree(dir string) (int64, error) {
	var stat syscall.Statfs_t
	err := syscall.Statfs(dir, &stat)
	return int64(stat.Bavail) * int64(stat.Bsize), err
}

func directoryBytes(dir string) (int64, error) {
	var size int64
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // An active worker may remove a file while it is measured.
		}
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			size += info.Size()
		} else if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	return size, err
}

func (d *disk) watch(ctx context.Context, workspace string) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				used, err := directoryBytes(workspace)
				free, diskErr := diskFree(d.cfg.WorkDir)
				if err != nil || diskErr != nil || used > d.cfg.MaxWorkspace || free < d.cfg.MinFree {
					cancel(errDisk)
					return
				}
			}
		}
	}()
	return ctx, func() {
		cancel(context.Canceled)
		<-done
	}
}
