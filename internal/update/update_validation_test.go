package update

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestValidateExecutableRejectsNonExecutableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-vocat")
	if err := os.WriteFile(path, []byte("not an executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := validateExecutable(context.Background(), path); err == nil {
		t.Fatal("validateExecutable accepted invalid file")
	}
}

func TestBackupAndReplaceRetainsPreviousBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux replacement behavior")
	}
	directory := t.TempDir()
	target := filepath.Join(directory, "vocat")
	replacement := filepath.Join(directory, "replacement")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacement, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := backupAndReplace(target, replacement); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(target + ".previous")
	if err != nil {
		t.Fatalf("read retained backup: %v", err)
	}
	if string(old) != "old" {
		t.Fatalf("backup = %q", old)
	}
}

func TestDefaultRepositoryAndDockerTargetResolution(t *testing.T) {
	if DefaultRepository != "karteous/bingoVo" {
		t.Fatalf("DefaultRepository = %q, want karteous/bingoVo", DefaultRepository)
	}

	origEnvPath := dockerEnvPath
	origDataDir := dockerDataDir
	t.Cleanup(func() {
		dockerEnvPath = origEnvPath
		dockerDataDir = origDataDir
	})

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dockerEnvPath = filepath.Join(tmpDir, "nonexistent.dockerenv")
	dockerDataDir = dataDir

	t.Setenv("VOCAT_CONTAINER", "docker")
	t.Setenv("VOCAT_UPDATE_TARGET", "")

	if !IsDockerContainer() {
		t.Fatal("expected IsDockerContainer() == true with VOCAT_CONTAINER=docker")
	}
	wantTarget := filepath.Join(dataDir, "bin", "vocat")
	if got := resolveDefaultTarget(); got != wantTarget {
		t.Fatalf("resolveDefaultTarget() = %q, want %q", got, wantTarget)
	}

	t.Setenv("VOCAT_UPDATE_TARGET", "/custom/vocat")
	if got := resolveDefaultTarget(); got != "/custom/vocat" {
		t.Fatalf("resolveDefaultTarget() override = %q, want /custom/vocat", got)
	}
}

func TestVersionProgressionOrder(t *testing.T) {
	pairs := [][2]string{
		{"0.0.0-dev", "0.0.0"},
		{"0.0.0", "0.0.1"},
		{"0.0.99", "0.1.0"},
		{"0.1.99", "0.2.0"},
	}
	for _, pair := range pairs {
		newer, err := IsNewerVersion(pair[0], pair[1])
		if err != nil {
			t.Fatalf("IsNewerVersion(%q, %q): %v", pair[0], pair[1], err)
		}
		if !newer {
			t.Fatalf("expected %q > %q", pair[1], pair[0])
		}
	}
}
