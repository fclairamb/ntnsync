package store

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
)

const junkFile = "junk-object"

// newCompactTestStore seeds a bare remote and returns a pushed, clean clone of
// it whose disk usage reads as usage percent, with a junk file in .git that
// only a re-clone removes.
func newCompactTestStore(ctx context.Context, t *testing.T, threshold, usage float64) (*LocalStore, string) {
	t.Helper()

	barePath := filepath.Join(t.TempDir(), "remote.git")
	if _, err := git.PlainInit(barePath, true); err != nil {
		t.Fatalf("init bare remote: %v", err)
	}

	cfg := newTestRemoteConfig(barePath, 1)
	cfg.CompactThreshold = threshold

	path := filepath.Join(t.TempDir(), "store")
	s, err := NewLocalStore(path,
		WithRemoteConfig(cfg),
		WithCreateBranchIfMissing(),
		WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	s.diskUsage = func(string) (float64, error) { return usage, nil }

	commitFile(ctx, t, s, "page.md", "content", "first commit")
	if err := s.Push(ctx); err != nil {
		t.Fatalf("push: %v", err)
	}

	if err := os.WriteFile(filepath.Join(path, ".git", junkFile), []byte("x"), filePerm); err != nil {
		t.Fatalf("write junk: %v", err)
	}
	return s, path
}

func junkExists(t *testing.T, path string) bool {
	t.Helper()

	_, err := os.Stat(filepath.Join(path, ".git", junkFile))
	return err == nil
}

func TestLocalStore_CompactIfNeeded(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		threshold   float64
		usage       float64
		prepare     func(ctx context.Context, t *testing.T, s *LocalStore)
		wantReclone bool
	}{
		{name: "above threshold", threshold: 50, usage: 60, wantReclone: true},
		{name: "at threshold", threshold: 50, usage: 50, wantReclone: true},
		{name: "below threshold", threshold: 50, usage: 40, wantReclone: false},
		{name: "disabled", threshold: 0, usage: 99, wantReclone: false},
		{
			name: "unpushed commit", threshold: 50, usage: 60, wantReclone: false,
			prepare: func(ctx context.Context, t *testing.T, s *LocalStore) {
				t.Helper()
				commitFile(ctx, t, s, "unpushed.md", "x", "unpushed")
			},
		},
		{
			name: "uncommitted change", threshold: 50, usage: 60, wantReclone: false,
			prepare: func(ctx context.Context, t *testing.T, s *LocalStore) {
				t.Helper()
				tx, err := s.BeginTx(ctx)
				if err != nil {
					t.Fatalf("begin tx: %v", err)
				}
				if err := tx.Write(ctx, "pending.md", []byte("x")); err != nil {
					t.Fatalf("write: %v", err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			s, path := newCompactTestStore(ctx, t, tt.threshold, tt.usage)
			if tt.prepare != nil {
				tt.prepare(ctx, t, s)
			}

			if err := s.CompactIfNeeded(ctx); err != nil {
				t.Fatalf("compact: %v", err)
			}

			if got := !junkExists(t, path); got != tt.wantReclone {
				t.Errorf("recloned = %v, want %v", got, tt.wantReclone)
			}
			if got := readTestFile(t, path, "page.md"); got != "content" {
				t.Errorf("page.md = %q, want %q", got, "content")
			}
			for _, leftover := range []string{path + compactTmpSuffix, path + compactOldSuffix} {
				if _, err := os.Stat(leftover); !os.IsNotExist(err) {
					t.Errorf("%s left behind (stat err: %v)", leftover, err)
				}
			}
		})
	}
}

// TestLocalStore_CompactThenPush checks the store keeps working on the fresh
// clone, and that a second compaction is not attempted right away.
func TestLocalStore_CompactThenPush(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, path := newCompactTestStore(ctx, t, 50, 60)

	if err := s.CompactIfNeeded(ctx); err != nil {
		t.Fatalf("compact: %v", err)
	}
	if junkExists(t, path) {
		t.Fatal("first compaction did not re-clone")
	}

	commitFile(ctx, t, s, "after.md", "after", "after compaction")
	if err := s.Push(ctx); err != nil {
		t.Fatalf("push after compaction: %v", err)
	}

	if err := os.WriteFile(filepath.Join(path, ".git", junkFile), []byte("x"), filePerm); err != nil {
		t.Fatalf("write junk: %v", err)
	}
	if err := s.CompactIfNeeded(ctx); err != nil {
		t.Fatalf("second compact: %v", err)
	}
	if !junkExists(t, path) {
		t.Error("second compaction ran within compactMinInterval")
	}

	checkout := filepath.Join(t.TempDir(), "check")
	if _, err := git.PlainClone(checkout, false, &git.CloneOptions{
		URL:           s.remoteConfig.URL,
		ReferenceName: plumbing.NewBranchReferenceName(defaultBranch),
	}); err != nil {
		t.Fatalf("clone remote: %v", err)
	}
	if got := readTestFile(t, checkout, "after.md"); got != "after" {
		t.Errorf("remote after.md = %q, want %q", got, "after")
	}
}

func TestNewLocalStore_RemovesCompactLeftovers(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "store")
	for _, dir := range []string{path + compactTmpSuffix, path + compactOldSuffix} {
		if err := os.MkdirAll(dir, dirPerm); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	if _, err := NewLocalStore(path, WithLogger(slog.New(slog.DiscardHandler))); err != nil {
		t.Fatalf("create store: %v", err)
	}

	for _, dir := range []string{path + compactTmpSuffix, path + compactOldSuffix} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s survived (stat err: %v)", dir, err)
		}
	}
}

func TestParseCompactThresholdEnv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want float64
	}{
		{in: "", want: defaultCompactThreshold},
		{in: "0", want: 0},
		{in: "75", want: 75},
		{in: "80%", want: 80},
		{in: "12.5", want: 12.5},
		{in: "-1", want: defaultCompactThreshold},
		{in: "101", want: defaultCompactThreshold},
		{in: "abc", want: defaultCompactThreshold},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()

			if got := parseCompactThresholdEnv(tt.in); got != tt.want {
				t.Errorf("parseCompactThresholdEnv(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestDiskUsagePercent(t *testing.T) {
	t.Parallel()

	got, err := diskUsagePercent(t.TempDir())
	if err != nil {
		t.Fatalf("diskUsagePercent: %v", err)
	}
	if got < 0 || got > 100 {
		t.Errorf("diskUsagePercent = %v, want within [0, 100]", got)
	}
}
