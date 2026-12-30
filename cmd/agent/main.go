// Command agent is a read-only text interface to the event platform.
//
//	agent           interactive; needs LLM_API_KEY and LLM_MODEL
//	agent --demo    runs the scripted scenarios (no key needed)
//
// It logs in as AGENT_EMAIL / AGENT_PASSWORD (default: the seeded demo user
// carol@example.com) and acts only with that user's permissions.
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nuwanpriyamal/event-management-platform/internal/agent"
	"github.com/nuwanpriyamal/event-management-platform/internal/kratosclient"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	ctx := context.Background()
	kc := kratosclient.New(env("KRATOS_PUBLIC_URL", "http://localhost:4433"), env("KRATOS_ADMIN_URL", "http://localhost:4434"))
	email := env("AGENT_EMAIL", "carol@example.com")
	token, err := kc.Login(ctx, email, env("AGENT_PASSWORD", "events-demo-pass"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "login failed (did you run make seed?):", err)
		os.Exit(1)
	}
	api := env("API_URL", "http://localhost:8080")
	show := func(s agent.Step) {
		fmt.Printf("  → %s %v  [%s]\n", s.Call.Name, s.Call.Input, s.Summary)
	}

	if len(os.Args) > 1 && os.Args[1] == "--demo" {
		for _, sc := range agent.Scenarios() {
			fmt.Printf("\n=== %s (as %s)\n> %s\n", sc.Name, email, sc.Question)
			a := agent.New(api, token, sc.Model)
			a.OnStep = show
			res := a.Ask(ctx, sc.Question)
			fmt.Println(res.Answer)
		}
		return
	}

	key, model := os.Getenv("LLM_API_KEY"), os.Getenv("LLM_MODEL")
	if key == "" || model == "" {
		fmt.Fprintln(os.Stderr, "set LLM_API_KEY and LLM_MODEL for interactive mode, or run with --demo")
		os.Exit(2)
	}
	a := agent.New(api, token, agent.NewMessagesModel(os.Getenv("LLM_BASE_URL"), key, model))
	a.OnStep = show
	fmt.Printf("Signed in as %s. Read-only. Ask about your events (empty line to quit).\n", email)
	in := bufio.NewScanner(os.Stdin)
	for {
		fmt.Print("> ")
		if !in.Scan() || strings.TrimSpace(in.Text()) == "" {
			return
		}
		res := a.Ask(ctx, in.Text())
		fmt.Println(res.Answer)
	}
}
