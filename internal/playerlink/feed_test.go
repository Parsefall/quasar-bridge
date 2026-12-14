package playerlink

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOrionAccountRelay(t *testing.T) {
	if testing.Short() {
		t.Skip("uses a temporary unix socket")
	}
	path := filepath.Join(t.TempDir(), "f")
	from, writer := io.Pipe()
	reader, to := io.Pipe()
	defer writer.Close()
	defer reader.Close()
	done := make(chan error, 1)
	go func() { done <- feedRelay(path, from, to); to.Close() }()
	scan := bufio.NewReader(reader)
	line, e := scan.ReadString('\n')
	if e != nil || line != "ready\n" {
		t.Fatal(e, line)
	}
	c, end := context.WithTimeout(t.Context(), 2*time.Second)
	defer end()
	go func() {
		var q query
		json.NewDecoder(scan).Decode(&q)
		json.NewEncoder(writer).Encode(packet{q.ID, Feed{Home: []Card{{Video: "abcdef12345", Kind: "home", Title: "Test", Progress: 41}}}})
	}()
	f, e := readFeed(c, path, "home")
	if e != nil || len(f.Home) != 1 || f.Home[0].Progress != 41 {
		t.Fatal(e)
	}
	if _, e = readFeed(c, path, "anything"); e == nil {
		t.Fatal("arbitrary request")
	}
	old, _ := os.ReadFile(path + ".generation")
	go func() {
		var v query
		json.NewDecoder(scan).Decode(&v)
		ok := v.Scope == "sign_in" && v.Until >= time.Now().Unix()
		json.NewEncoder(writer).Encode(packet{v.ID, Feed{Opened: ok}})
	}()
	login, err := readFeed(c, path, "sign_in")
	updated, _ := os.ReadFile(path + ".generation")
	if err != nil || !login.Opened || len(updated) != 26 || string(updated) == string(old) {
		t.Fatal("login confirmation or owner change failed")
	}
	if _, err := ReadFeed(c, "sign_in"); err == nil {
		t.Fatal("digest opened a window")
	}
	fmt.Fprintln(writer, "unlink")
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-c.Done():
		t.Fatal("timeout")
	}
	if _, err := os.Stat(path + ".generation"); !os.IsNotExist(err) {
		t.Fatal("stale generation")
	}
}
func TestOrionMalformedCard(t *testing.T) {
	f := Feed{Home: []Card{{Video: "bad", Title: "abc", Kind: "home"}}}
	if f.valid() {
		t.Fatal("bad ID")
	}
	f.Home[0].Video = "abcdef12345"
	f.Home[0].Progress = 200
	if f.valid() {
		t.Fatal("bad progress")
	}
	f.Home[0].Progress = 30
	f.Home[0].Kind = "upload"
	if f.valid() {
		t.Fatal("bad attribution")
	}
}
