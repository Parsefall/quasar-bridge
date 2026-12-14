package main

import "testing"

func TestOnlyOneSite(t *testing.T) {
	good := "# Netscape HTTP Cookie File\r\n#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t0\tSAMPLE\tfixture\r\n"
	if !youtubeOnly([]byte(good)) {
		t.Fatal("valid test export rejected")
	}
	for _, bad := range []string{"google.com", "youtube.com.other", "/youtube.com", "..youtube.com", "bad.local"} {
		if youtubeOnly([]byte(good + bad + "\tTRUE\t/\tTRUE\t0\tSAMPLE\tfixture\n")) {
			t.Fatal("mixed file accepted")
		}
	}
	if youtubeOnly([]byte("# Netscape HTTP Cookie File\n")) {
		t.Fatal("empty file")
	}
}
