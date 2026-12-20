package sched

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("# keys\nWMS_TEST_A=one\n\nWMS_TEST_B = \"two words\"\nWMS_TEST_C=file\nno equals sign"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WMS_TEST_C", "environment")
	for _, k := range []string{"WMS_TEST_A", "WMS_TEST_B"} {
		t.Cleanup(func() { os.Unsetenv(k) })
	}
	if err := loadEnv(path); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"WMS_TEST_A": "one", "WMS_TEST_B": "two words", "WMS_TEST_C": "environment"} {
		if got := os.Getenv(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if err := loadEnv(filepath.Join(t.TempDir(), "none")); err != nil {
		t.Errorf("a missing file: %v", err)
	}
}

func TestParallelRuns(t *testing.T) {
	t.Setenv(parallelEnv, "")
	os.Unsetenv(parallelEnv)
	if got, err := parallelRuns(); err != nil || got != parallel {
		t.Errorf("unset: %d, %v, want %d", got, err, parallel)
	}
	for v, want := range map[string]int{"": parallel, " ": parallel, "1": 1, "2": 2, " 6 ": 6} {
		t.Setenv(parallelEnv, v)
		if got, err := parallelRuns(); err != nil || got != want {
			t.Errorf("%s=%q: %d, %v, want %d", parallelEnv, v, got, err, want)
		}
	}
	for _, v := range []string{"0", "-1", "two", "2.5"} {
		t.Setenv(parallelEnv, v)
		if _, err := parallelRuns(); err == nil {
			t.Errorf("%s=%q was taken", parallelEnv, v)
		}
	}
}
