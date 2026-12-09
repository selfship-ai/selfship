package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/selfship-ai/selfship/internal/auth"
	"github.com/selfship-ai/selfship/internal/config"
)

func accountEndpoints() auth.Endpoints {
	cfg, err := config.Parse(nil)
	if err != nil {
		return auth.FromEnv()
	}
	ep := auth.FromEnv()
	if cfg.AccountAPI != "" {
		ep.API = cfg.AccountAPI
	}
	if cfg.AccountIssuer != "" {
		ep.Issuer = cfg.AccountIssuer
	}
	if cfg.CLIClientID != "" {
		ep.ClientID = cfg.CLIClientID
	}
	return ep
}

func homeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// checkAccount gates init and start. Release builds require a credential
// file; source builds print a notice and continue.
func checkAccount() int {
	notice, err := auth.CheckAccount(homeDir())
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	if notice != "" {
		fmt.Fprintln(os.Stderr, notice)
	}
	return 0
}

func runLogin() int {
	openBrowser := true
	ifNeeded := false
	for _, arg := range os.Args[2:] {
		switch arg {
		case "--no-browser":
			openBrowser = false
		case "--if-needed":
			ifNeeded = true
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	home := homeDir()
	ep := accountEndpoints()
	if ifNeeded {
		creds, err := auth.EnsureSession(ctx, home, ep)
		if err == nil {
			if creds.Email != "" {
				fmt.Printf("Already signed in as %s\n", creds.Email)
			} else {
				fmt.Println("Already signed in.")
			}
			return 0
		}
	}
	creds, err := auth.Login(ctx, home, ep, auth.LoginOptions{OpenBrowser: openBrowser, Interactive: stdinIsTerminal()})
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	fmt.Printf("Signed in as %s\n", creds.Email)
	return 0
}

func runLogout() int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := auth.Revoke(ctx, homeDir(), accountEndpoints()); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	fmt.Println("Signed out. Local capture stops the next time the daemon is started.")
	return 0
}

func runWhoami() int {
	verify := false
	for _, arg := range os.Args[2:] {
		if arg == "--verify" {
			verify = true
		}
	}
	home := homeDir()
	if verify {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		creds, err := auth.SyncAccount(ctx, home, accountEndpoints())
		if err != nil {
			fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
			return 1
		}
		fmt.Println(auth.Summary(creds))
		return 0
	}
	creds, err := auth.Load(home)
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	fmt.Println(auth.Summary(creds))
	return 0
}
