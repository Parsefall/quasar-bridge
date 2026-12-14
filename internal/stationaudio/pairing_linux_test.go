package stationaudio

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrionSetupSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "example")
	file := "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tREFERENCE\tTEST_ONLY\n"
	fn := func(ctx context.Context, in []byte) string {
		if string(in) == file {
			return "ok"
		}
		return "login"
	}
	exchange := func(ops string) string {
		var out strings.Builder
		serveSetup(t.Context(), strings.NewReader(ops), &out, path, fn)
		if strings.Contains(out.String(), "REFERENCE") || strings.Contains(out.String(), "TEST_ONLY") {
			t.Fatal("data echoed")
		}
		return strings.TrimPrefix(out.String(), "orion-youtube-1\n")
	}
	pair := func(f string) string { return fmt.Sprintf("pair %d\n%s", len(f), f) }
	if x := exchange("status\n" + pair(file) + "status\ntest\nquit\n"); x != "empty\nok\npaired\nok\n" {
		t.Fatal(x)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe mode")
	}
	if x := exchange(pair(file + "\n.google.com\tTRUE\t/\tTRUE\t0\tT\tT\n")); x != "invalid\n" {
		t.Fatal(x)
	}
	if x := exchange(pair(strings.ReplaceAll(file, "TEST_ONLY", "bad")) + "test\n"); x != "login\nok\n" {
		t.Fatal(x)
	}
	if x := exchange("remove\nstatus\n"); x != "empty\nempty\n" {
		t.Fatal(x)
	}
	if x := exchange("pair 65537\n"); x != "invalid\n" {
		t.Fatal(x)
	}
	if x := exchange("export\n"); x != "invalid\n" {
		t.Fatal(x)
	}
}
