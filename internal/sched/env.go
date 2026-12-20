package sched

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

const (
	envFile     = ".env"
	parallelEnv = "PARALLEL_RUNS"
)

func loadEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		name, value, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		name, value = strings.TrimSpace(name), strings.Trim(strings.TrimSpace(value), `"'`)
		if _, set := os.LookupEnv(name); !set {
			os.Setenv(name, value)
		}
	}
	return sc.Err()
}

// parallelRuns is how many runs are ingested at the same time: PARALLEL_RUNS
// from the environment or .env, or parallel when it is unset or empty.
func parallelRuns() (int, error) {
	v := strings.TrimSpace(os.Getenv(parallelEnv))
	if v == "" {
		return parallel, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s=%q: want a whole number of 1 or more", parallelEnv, v)
	}
	return n, nil
}
