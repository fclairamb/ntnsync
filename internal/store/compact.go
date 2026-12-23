package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/go-git/go-git/v5"
)

const (
	// compactMinInterval is the minimum delay between two compaction attempts
	// of the same store. Without it a volume that stays above the threshold
	// even after compaction (the checkout itself is that large) would be
	// re-cloned after every commit.
	compactMinInterval = time.Hour

	compactTmpSuffix = ".compact"
	compactOldSuffix = ".old"
)

// errDiskUsageUnsupported is returned where disk usage cannot be measured.
var errDiskUsageUnsupported = errors.New("disk usage measurement not supported on this platform")

// Compacter is implemented by stores that can reclaim disk space.
type Compacter interface {
	// CompactIfNeeded reclaims disk space when the volume holding the store
	// is fuller than the configured threshold. It is a no-op otherwise.
	CompactIfNeeded(ctx context.Context) error
}

// MaybeCompact compacts st when it supports compaction. Failures are logged
// and swallowed: compaction is housekeeping and must never fail a sync.
func MaybeCompact(ctx context.Context, st Store) {
	c, ok := st.(Compacter)
	if !ok {
		return
	}
	if err := c.CompactIfNeeded(ctx); err != nil {
		slog.WarnContext(ctx, "store compaction failed", "error", err)
	}
}

// CompactIfNeeded replaces the local clone with a fresh shallow clone when the
// volume holding it is used above RemoteConfig.CompactThreshold percent.
//
// go-git never packs or prunes: every periodic commit and every pull leaves
// loose objects and packs behind, so the clone only grows. As everything is
// pushed, the remote holds the full state and a fresh clone (shallow by
// default, see NTN_GIT_DEPTH) is the cheapest way to get back to a minimal
// footprint. The clone is only replaced when HEAD is pushed and the working
// tree is clean, so no data can be lost.
func (s *LocalStore) CompactIfNeeded(ctx context.Context) error {
	threshold := s.remoteConfig.GetCompactThreshold()
	if threshold <= 0 || !s.IsRemoteEnabled() {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.lastCompactAttempt.IsZero() && time.Since(s.lastCompactAttempt) < compactMinInterval {
		return nil
	}

	usage, err := s.diskUsage(s.rootPath)
	if errors.Is(err, errDiskUsageUnsupported) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("measure disk usage: %w", err)
	}
	if usage < threshold {
		return nil
	}

	s.lastCompactAttempt = time.Now()

	s.logger.InfoContext(ctx, "disk usage above threshold, compacting local clone",
		"path", s.rootPath, "usage_percent", usage, "threshold_percent", threshold)

	if reason := s.compactBlockerLocked(); reason != "" {
		s.logger.WarnContext(ctx, "skipping compaction", "path", s.rootPath, "reason", reason)
		return nil
	}

	if recloneErr := s.recloneLocked(ctx); recloneErr != nil {
		return recloneErr
	}

	after, err := s.diskUsage(s.rootPath)
	if err != nil {
		after = -1
	}
	s.logger.InfoContext(ctx, "local clone compacted",
		"path", s.rootPath, "usage_percent_before", usage, "usage_percent_after", after)
	return nil
}

// compactBlockerLocked returns why the clone cannot be replaced safely, or ""
// when it can. Caller must hold s.mu.
func (s *LocalStore) compactBlockerLocked() string {
	head, err := s.repo.Head()
	if err != nil {
		return "no HEAD: " + err.Error()
	}
	if head.Hash() != s.remoteTrackingHash() {
		return "local commits are not pushed"
	}

	worktree, err := s.repo.Worktree()
	if err != nil {
		return "get worktree: " + err.Error()
	}
	status, err := worktree.Status()
	if err != nil {
		return "worktree status: " + err.Error()
	}
	if !status.IsClean() {
		return "working tree has uncommitted changes"
	}

	same, err := sameDevice(s.rootPath, filepath.Dir(filepath.Clean(s.rootPath)))
	if err != nil {
		return "compare devices: " + err.Error()
	}
	if !same {
		// The store is a mount point: the sibling directories used for the
		// swap would land on another volume and the rename would fail.
		return "store directory is a mount point, mount its parent instead"
	}
	return ""
}

// recloneLocked clones the remote next to the store and swaps the directories.
// Caller must hold s.mu.
func (s *LocalStore) recloneLocked(ctx context.Context) error {
	root := filepath.Clean(s.rootPath)
	tmp := root + compactTmpSuffix
	old := root + compactOldSuffix

	if err := removeCompactLeftovers(root); err != nil {
		return err
	}

	if _, err := s.cloneFromRemote(tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("clone into %s: %w", tmp, err)
	}

	if err := os.Rename(root, old); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("move current clone aside: %w", err)
	}
	if err := os.Rename(tmp, root); err != nil {
		if restoreErr := os.Rename(old, root); restoreErr != nil {
			return fmt.Errorf("move fresh clone in: %w (restore failed: %w)", err, restoreErr)
		}
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("move fresh clone in: %w", err)
	}

	// The repository returned by the clone is bound to tmp: reopen it.
	repo, err := git.PlainOpen(root)
	if err != nil {
		return fmt.Errorf("open fresh clone: %w", err)
	}
	s.repo = repo

	if err := os.RemoveAll(old); err != nil {
		s.logger.WarnContext(ctx, "failed to remove previous clone", "path", old, "error", err)
	}
	return nil
}

// removeCompactLeftovers removes what an interrupted compaction left next to
// the store directory.
func removeCompactLeftovers(root string) error {
	for _, dir := range []string{root + compactTmpSuffix, root + compactOldSuffix} {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove compaction leftover %s: %w", dir, err)
		}
	}
	return nil
}
