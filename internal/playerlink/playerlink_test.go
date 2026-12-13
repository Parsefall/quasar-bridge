package playerlink

import (
	"bufio"
	"encoding/json/v2"
	"io"
	"net"
	"testing"
)

func TestOrionRelay(t *testing.T) {
	for _, s := range []string{"", "https://example.com", "file:bad", "a\nb", "  "} {
		if valid(s) {
			t.Fatal(s)
		}
	}
	if !valid("Группа крови") {
		t.Fatal("valid search refused")
	}
	for _, status := range []string{"opened", "failed", "forged"} {
		a, b := net.Pipe()
		input := make(chan string, 1)
		input <- status
		r, w := io.Pipe()
		done := make(chan error, 1)
		go func() { done <- serve(a, input, w); a.Close(); w.Close() }()
		_, _ = io.WriteString(b, "{\"query\":\"Группа крови\"}\n")
		line, err := bufio.NewReader(r).ReadBytes('\n')
		var req Request
		if err != nil || json.Unmarshal(line, &req) != nil || req.Query != "Группа крови" {
			t.Fatal(err)
		}
		got, err := bufio.NewReader(b).ReadString('\n')
		b.Close()
		_, _ = io.ReadAll(r)
		if err != nil || (<-done) != nil || (got == "opened\n") != (status == "opened") {
			t.Fatal(err, string(got))
		}
		b.Close()
		r.Close()
	}
}
