package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeEnvFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadEnvFile(t *testing.T) {
	p := writeEnvFile(t, "# comment\r\n"+
		"OTHER=1\n"+
		"DEPLOY_KEY=\"-----BEGIN OPENSSH PRIVATE KEY-----\n"+
		"b3BlbnNzaC1rZXktdjEAAAAABG5vbmU=\n"+
		"-----END OPENSSH PRIVATE KEY-----\"\n"+
		"export PXL_RUN_TOKEN = \"rt_abc\"\r\n"+
		"PXL_RUN_URL='https://example.test/'\n")
	got, err := readEnvFile(p, "PXL_RUN_TOKEN", "PXL_RUN_URL")
	if err != nil {
		t.Fatal(err)
	}
	if got["PXL_RUN_TOKEN"] != "rt_abc" || got["PXL_RUN_URL"] != "https://example.test/" || len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}

func TestParseFlagsEnvFile(t *testing.T) {
	args := func(file string) []string {
		return []string{"-env-file", file, "-label", "a", "-kind", "soak", "-tool", "gatling", "-commit", "c", "--", "x"}
	}
	t.Setenv("PXL_RUN_URL", "")

	t.Setenv("PXL_RUN_TOKEN", "")
	c, err := parseFlags(args(writeEnvFile(t, "PXL_RUN_TOKEN=rt_file\n")))
	if err != nil || c.token != "rt_file" {
		t.Fatalf("token from the file: %q, %v", c.token, err)
	}
	for _, kv := range toolEnv(os.Environ(), "id") {
		if strings.Contains(kv, "rt_file") {
			t.Fatalf("the load tool got the token: %s", kv)
		}
	}

	t.Setenv("PXL_RUN_TOKEN", "rt_env")
	if c, err = parseFlags(args(writeEnvFile(t, "PXL_RUN_TOKEN=rt_file\n"))); err != nil || c.token != "rt_env" {
		t.Fatalf("the environment wins: %q, %v", c.token, err)
	}

	t.Setenv("PXL_RUN_TOKEN", "")
	if _, err = parseFlags(args(writeEnvFile(t, "OTHER=1\n"))); err == nil || !strings.Contains(err.Error(), "neither") {
		t.Fatalf("no token anywhere: %v", err)
	}
	if _, err = parseFlags(args(filepath.Join(t.TempDir(), "missing"))); err == nil || !strings.Contains(err.Error(), "-env-file") {
		t.Fatalf("a missing file: %v", err)
	}
	if _, err = parseFlags(args(writeEnvFile(t, "PXL_RUN_TOKEN=rt_file\nPXL_RUN_URL=http://example.test/\n"))); err == nil {
		t.Fatal("http to another host from the file must be refused")
	}
}
