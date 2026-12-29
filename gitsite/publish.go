package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	deployTimeout = 15 * time.Minute
	// Netlify limits deploys per day, so a failing one is not retried on every
	// timer run.
	failureBackoff = time.Hour
)

// publish builds and deploys the site if anything it depends on has changed
// since the last successful deploy.
func publish(cfg *Config, stateDir string, force bool) error {
	token, siteID := os.Getenv("NETLIFY_AUTH_TOKEN"), os.Getenv("NETLIFY_SITE_ID")
	if token == "" || siteID == "" {
		return errors.New("publish: NETLIFY_AUTH_TOKEN and NETLIFY_SITE_ID must be set")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(stateDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() // also releases the lock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			log.Print("another publish is running")
			return nil
		}
		return fmt.Errorf("lock: %w", err)
	}

	// Holding the lock, so anything left by a killed run is stale.
	stale, _ := filepath.Glob(filepath.Join(stateDir, "work-*"))
	for _, dir := range stale {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	work, err := os.MkdirTemp(stateDir, "work-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	fingerprint, err := fingerprint(cfg, siteID, work)
	if err != nil {
		return err
	}
	stateFile := filepath.Join(stateDir, "published")
	if last, err := os.ReadFile(stateFile); !force && err == nil && string(last) == fingerprint {
		return nil
	}
	failedFile := filepath.Join(stateDir, "failed")
	if info, err := os.Stat(failedFile); !force && err == nil && time.Since(info.ModTime()) < failureBackoff {
		if last, err := os.ReadFile(failedFile); err == nil && string(last) == fingerprint {
			log.Printf("not retrying the deploy that failed at %s until %s; use -force to retry now",
				info.ModTime().Format(time.RFC3339), info.ModTime().Add(failureBackoff).Format(time.RFC3339))
			return nil
		}
	}

	out := filepath.Join(work, "site")
	if err := build(cfg, out); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), deployTimeout)
	defer cancel()
	id, err := newNetlify(token).deploy(ctx, siteID, out)
	if err != nil {
		return errors.Join(fmt.Errorf("deploy: %w", err), os.WriteFile(failedFile, []byte(fingerprint), 0o600))
	}
	log.Printf("published deploy %s", id)
	if err := os.Remove(failedFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp := stateFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(fingerprint), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, stateFile)
}

// fingerprint covers the config, this binary, the target site and the refs that
// would be published.
func fingerprint(cfg *Config, siteID, tmp string) (string, error) {
	h := sha256.New()
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	fmt.Fprintf(h, "\x00%s\x00%s\x00%s\x00", cfg.raw, cfg.GitRoot, siteID)

	git, err := newGitRunner(cfg, tmp)
	if err != nil {
		return "", err
	}
	for _, p := range cfg.Projects {
		r, err := git.refs(cfg.repoPath(p.Name))
		if err != nil {
			return "", fmt.Errorf("%s: %w", p.Name, err)
		}
		fmt.Fprintf(h, "%s %v\n", p.Name, r)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
