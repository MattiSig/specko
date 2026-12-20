package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A single worker owns this directory. Persist only the fields needed to
// revalidate a delivery with GitHub, never PR bodies or credentials.
type syncJob struct {
	Event    string
	Delivery delivery
	Attempts int
	After    time.Time
}
type jobQueue string

func openQueue(path string) (jobQueue, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("set SPECKO_SYNC_DIR to an absolute private persistent directory")
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("sync directory must be private (0700)")
	}
	return jobQueue(path), nil
}

func (q jobQueue) add(j syncJob) error { return q.save(j, "") }

func (q jobQueue) save(j syncJob, path string) error {
	f, err := os.CreateTemp(string(q), ".delivery-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if path == "" {
		path = f.Name() + ".job"
	}
	if err = json.NewEncoder(f).Encode(j); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(string(q))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

type processJob func(context.Context, syncJob) error

func (q jobQueue) run(ctx context.Context, process processJob) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		q.drain(ctx, process)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (q jobQueue) drain(ctx context.Context, process processJob) {
	files, err := os.ReadDir(string(q))
	if err != nil {
		log.Printf("sync queue: %v", err)
		return
	}
	for _, f := range files {
		if ctx.Err() != nil {
			return
		}
		if !strings.HasPrefix(f.Name(), ".delivery-") || !strings.HasSuffix(f.Name(), ".job") || !f.Type().IsRegular() {
			continue
		}
		path := filepath.Join(string(q), f.Name())
		if err := q.attempt(ctx, path, process); err != nil {
			log.Printf("sync queue %s: %v", f.Name(), err)
		}
	}
}

func (q jobQueue) attempt(ctx context.Context, path string, process processJob) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var j syncJob
	if err = json.Unmarshal(b, &j); err != nil {
		return err
	}
	if j.After.After(time.Now()) {
		return nil
	}
	timeout, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err = process(timeout, j); err == nil {
		return os.Remove(path)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	log.Printf("sync %s attempt %d: %v", filepath.Base(path), j.Attempts+1, err)
	delays := [...]time.Duration{15 * time.Second, time.Minute, 5 * time.Minute}
	if j.Attempts >= len(delays) {
		log.Printf("sync needs review: %s.failed", filepath.Base(path))
		return os.Rename(path, path+".failed")
	}
	j.After = time.Now().Add(delays[j.Attempts])
	j.Attempts++
	return q.save(j, path)
}
