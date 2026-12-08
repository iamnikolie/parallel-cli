package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckBaseURL(t *testing.T) {
	ok := []string{
		"https://api.parallel.ai",
		"https://proxy.example.com/parallel",
		"http://localhost:8080",
		"http://127.0.0.1:41234",
		"http://[::1]:9000",
	}
	for _, u := range ok {
		if err := CheckBaseURL(u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	bad := []string{
		"http://api.parallel.ai",
		"http://10.0.0.5:8080",
		"http://localhost.example.com",
		"ftp://api.parallel.ai",
		"api.parallel.ai",
		"https://user:pass@api.parallel.ai",
		"",
	}
	for _, u := range bad {
		if err := CheckBaseURL(u); err == nil {
			t.Errorf("%s: accepted", u)
		}
	}
}

func TestValidateRejectsPlainHTTPBaseURL(t *testing.T) {
	c := &Config{APIKey: "k", BaseURL: "http://proxy.example.com"}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Fatalf("err = %v", err)
	}
}

func TestProfileNameStaysInBase(t *testing.T) {
	base := t.TempDir()
	t.Setenv("PARALLEL_CLI_HOME", base)
	for _, p := range []string{"../other", "..", ".", "a/b", `a\b`, "work space"} {
		if _, err := Path(p); err == nil {
			t.Errorf("profile %q accepted", p)
		}
		if _, err := Save("k", p); err == nil {
			t.Errorf("Save with profile %q accepted", p)
		}
	}
	got, err := Path("work.2-a_b")
	if err != nil || got != filepath.Join(base, "work.2-a_b", "config.yaml") {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestSaveTightensExistingModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix modes")
	}
	base := t.TempDir()
	t.Setenv("PARALLEL_CLI_HOME", base)
	dir := filepath.Join(base, "default")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("api_key: old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o755) // undo umask so the test starts loose
	os.Chmod(path, 0o644)
	if _, err := Save("new", "default"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %04o, want 0600", st.Mode().Perm())
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %04o, want 0700", st.Mode().Perm())
	}
}

func TestLoadWarnsOnLooseFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix modes")
	}
	base := t.TempDir()
	t.Setenv("PARALLEL_CLI_HOME", base)
	t.Setenv("PARALLEL_API_KEY", "")
	t.Setenv("PARALLEL_BASE_URL", "")
	path, _ := Save("k", "default")
	c, err := Load("default")
	if err != nil || len(c.Warnings) != 0 {
		t.Fatalf("0600 file: warnings %v err %v", c.Warnings, err)
	}
	os.Chmod(path, 0o644)
	c, err = Load("default")
	if err != nil || len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "chmod 600") {
		t.Fatalf("0644 file: warnings %v err %v", c.Warnings, err)
	}
}
