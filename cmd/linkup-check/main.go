package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kmradished/GOsapiens/internal/linkupcheck"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintf(os.Stderr, "LinkUp check failed: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	defaultURL := os.Getenv("APP_URL")
	if defaultURL == "" {
		defaultURL = "http://127.0.0.1:8080"
	}
	defaultProfileURL := os.Getenv("PROFILE_URL")
	if defaultProfileURL == "" {
		defaultProfileURL = "http://127.0.0.1:8081"
	}

	flags := flag.NewFlagSet("linkup-check", flag.ContinueOnError)
	flags.SetOutput(os.Stdout)

	appURL := flags.String("app-url", defaultURL, "Backend URL")
	profileURL := flags.String("profile-url", defaultProfileURL, "Profile API URL")
	actor := flags.String("actor", "u1", "Scenario actor ID")
	timeout := flags.Duration("timeout", 2*time.Minute, "Overall scenario timeout")
	reportFile := flags.String(
		"report",
		filepath.Join(os.TempDir(), "gosapiens-linkup-report.json"),
		"JSON report file",
	)
	verifySaved := flags.Bool(
		"verify-saved",
		false,
		"Verify an existing report without changing business data",
	)

	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if *timeout <= 0 || strings.TrimSpace(*reportFile) == "" {
		return fmt.Errorf("timeout must be positive and report path must not be empty")
	}

	var saved linkupcheck.Report
	if *verifySaved {
		var err error
		saved, err = readReport(*reportFile)
		if err != nil {
			return err
		}
	}

	databaseURL := os.Getenv("DATABASE_URL")
	if strings.TrimSpace(databaseURL) == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()

	api, err := linkupcheck.NewHTTP(*appURL, client, os.Stdout)
	if err != nil {
		return err
	}

	var profiles *linkupcheck.HTTP
	if !*verifySaved {
		profiles, err = linkupcheck.NewHTTP(*profileURL, client, os.Stdout)
		if err != nil {
			return err
		}
	}

	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return fmt.Errorf("invalid DATABASE_URL")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"

	stop, cancelStop := signal.NotifyContext(
		context.Background(), os.Interrupt, syscall.SIGTERM,
	)
	defer cancelStop()

	ctx, cancel := context.WithTimeout(stop, *timeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("open verification database: %w", err)
	}
	defer pool.Close()

	connect, cancelConnect := context.WithTimeout(ctx, 5*time.Second)
	err = pool.Ping(connect)
	cancelConnect()
	if err != nil {
		return fmt.Errorf("connect verification database: %w", err)
	}

	readPair, err := linkupcheck.NewPairReader(pool)
	if err != nil {
		return err
	}
	scenario, err := linkupcheck.NewScenario(api, readPair, os.Stdout)
	if err != nil {
		return err
	}

	if *verifySaved {
		if err := scenario.VerifySaved(ctx, saved); err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "Checkpoint verified: %s\n", *reportFile)
		return nil
	}

	report, err := scenario.Run(ctx, *actor)
	if err != nil {
		return err
	}
	if err := scenario.CheckLegacy(ctx, profiles, report); err != nil {
		return err
	}
	if err := scenario.VerifySaved(ctx, report); err != nil {
		return fmt.Errorf("verify completed scenario: %w", err)
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(*reportFile, data, 0600); err != nil {
		return fmt.Errorf("save report: %w", err)
	}

	fmt.Fprintf(os.Stdout, "LinkUp passed. Report: %s\n", *reportFile)
	return nil
}

func readReport(path string) (linkupcheck.Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return linkupcheck.Report{}, fmt.Errorf("load report: %w", err)
	}

	var report linkupcheck.Report
	if err := json.Unmarshal(data, &report); err != nil {
		return linkupcheck.Report{}, fmt.Errorf("decode report: %w", err)
	}
	if err := report.Validate(); err != nil {
		return linkupcheck.Report{}, fmt.Errorf("invalid report: %w", err)
	}

	return report, nil
}
