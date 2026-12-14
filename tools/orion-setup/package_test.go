package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBundle(t *testing.T) {
	dir := os.Getenv("ORION_LOCAL_PACKAGES")
	if dir == "" {
		t.Skip("requires pinned upstream packages")
	}
	out, e := os.Create(filepath.Join(dir, "rehearsal.tar.gz"))
	if e != nil {
		t.Fatal(e)
	}
	defer out.Close()
	if e = assemble(out, func(p part) ([]byte, error) { return os.ReadFile(filepath.Join(dir, p.Name+".pkg")) }); e != nil {
		t.Fatal(e)
	}
}
func TestPackageGuards(t *testing.T) {
	for _, s := range []string{"a/../file", "../file", "a//b", "/tmp/x", "x\\y", "C:/tmp/file"} {
		if validPath(s) {
			t.Fatal(s)
		}
	}
	if validPart(part{Size: 1, SHA256: "bad"}, []byte{1}) {
		t.Fatal("bad digest")
	}
}
