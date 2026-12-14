package main

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"time"

	"quasarbridge/internal/chatgpt"
	"quasarbridge/internal/llm"
)

// First-use setup only. The client receives an authorization URL but never
// an account token. An existing account cannot be replaced by this wizard.
func orionSetupLogin() error {
	const root = "/data/opt/quasar-bridge/"
	if _, e := os.Stat(root + "orion-fresh/profile.sh"); e != nil {
		return e
	}
	if _, e := os.Stat(root + "endpoint-backup.json"); !os.IsNotExist(e) {
		return fmt.Errorf("active installation")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	store := &chatgpt.Store{Path: root + "chatgpt-auth.json"}
	status, e := store.Status(ctx)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if !status.SignedIn {
		a, e := store.BeginLogin(ctx, 1455)
		if e != nil {
			return e
		}
		fmt.Println(a.AuthorizationURL())
		s := bufio.NewScanner(os.Stdin)
		if !s.Scan() || !a.Matches(s.Text()) {
			return fmt.Errorf("wrong callback")
		}
		if e = a.Complete(ctx, s.Text()); e != nil {
			return e
		}
	}
	client := &llm.Client{API: "chatgpt", AccessToken: store.Token, HTTP: http.DefaultClient}
	models, e := client.Models(ctx)
	if e != nil {
		return e
	}
	allowed := regexp.MustCompile("^gpt-[a-zA-Z0-9._-]{1,70}$")
	for _, m := range models {
		if allowed.MatchString(m.ID) {
			fmt.Println("model " + m.ID)
			return nil
		}
	}
	return fmt.Errorf("missing model")
}
