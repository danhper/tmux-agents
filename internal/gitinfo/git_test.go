package gitinfo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParsePorcelainAndNumstat(t *testing.T) {
	var st Status
	ParsePorcelain("M  staged.go\n M unstaged.go\nMM both.go\n?? new.txt\nR  old.go -> renamed.go\n", &st)
	if len(st.Staged) != 3 {
		t.Fatalf("staged = %+v, want 3", st.Staged)
	}
	if len(st.Unstaged) != 2 {
		t.Fatalf("unstaged = %+v, want 2", st.Unstaged)
	}
	if len(st.Untracked) != 1 || st.Untracked[0].Path != "new.txt" {
		t.Fatalf("untracked = %+v", st.Untracked)
	}
	if st.Staged[2].Path != "renamed.go" {
		t.Fatalf("rename target = %q, want renamed.go", st.Staged[2].Path)
	}

	ins, del, files := ParseNumstat("12\t3\ta.go\n-\t-\tbin.dat\n4\t1\tb.go\n")
	if ins != 16 || del != 4 || len(files) != 3 {
		t.Fatalf("numstat = +%d -%d files=%v", ins, del, files)
	}
}

func TestProbeRepoAndWorktreeShareGroup(t *testing.T) {
	root := t.TempDir()
	mainRepo := filepath.Join(root, "my-repo")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runCmd(t, mainRepo, "git", "init", "-b", "main")
	runCmd(t, mainRepo, "git", "config", "user.email", "test@example.com")
	runCmd(t, mainRepo, "git", "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(mainRepo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmd(t, mainRepo, "git", "add", "README.md")
	runCmd(t, mainRepo, "git", "commit", "-m", "init")

	wtDir := filepath.Join(root, "my-repo-wt")
	runCmd(t, mainRepo, "git", "worktree", "add", "-b", "feat/x", wtDir)

	mainID := ProbeRepo(context.Background(), mainRepo)
	wtID := ProbeRepo(context.Background(), wtDir)

	if mainID.GroupName != "my-repo" || wtID.GroupName != "my-repo" {
		t.Fatalf("expected shared group name my-repo: main=%+v wt=%+v", mainID, wtID)
	}
	if mainID.GroupKey != wtID.GroupKey {
		t.Fatalf("expected shared GroupKey: main=%q wt=%q", mainID.GroupKey, wtID.GroupKey)
	}
	if mainID.IsWorktree || !wtID.IsWorktree {
		t.Fatalf("worktree flags wrong: main=%v wt=%v", mainID.IsWorktree, wtID.IsWorktree)
	}
	if wtID.Branch != "feat/x" {
		t.Fatalf("wt branch = %q, want feat/x", wtID.Branch)
	}

	// Symlinked path to main repo must share the same GroupKey (e.g. macOS /var -> /private/var).
	symRoot := filepath.Join(root, "sym-link")
	if err := os.Symlink(mainRepo, symRoot); err != nil {
		t.Fatal(err)
	}
	symID := ProbeRepo(context.Background(), symRoot)
	if symID.GroupKey != mainID.GroupKey || symID.GroupKey != wtID.GroupKey {
		t.Fatalf("expected symlinked repo to share GroupKey: sym=%q main=%q wt=%q", symID.GroupKey, mainID.GroupKey, wtID.GroupKey)
	}
}

func runCmd(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, out)
	}
}
