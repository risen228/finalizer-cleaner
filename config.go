package main

import (
	"flag"
	"strings"
	"time"
)

type Config struct {
	Namespaces  []string
	Finalizers  []string
	Kinds       []string
	Interactive bool
	DryRun      bool
	Verbose     bool
	Timeout     time.Duration
}

func ParseConfig() *Config {
	var (
		nsFlag      = flag.String("namespaces", "", "comma-separated list of namespaces (empty=all, interactive if not set)")
		fzFlag      = flag.String("finalizers", "", "comma-separated list of finalizers to remove (empty=all)")
		kindsFlag   = flag.String("kinds", "", "comma-separated Group/Version/Kind triplets (empty=all)")
		interactive = flag.Bool("interactive", false, "force interactive selection with TUI")
		dryRun      = flag.Bool("dry-run", false, "print objects that would be patched without mutating")
		verbose     = flag.Bool("verbose", false, "enable verbose logging")
		timeout     = flag.Duration("timeout", 30*time.Second, "client-go HTTP timeout")
	)

	flag.Parse()

	return &Config{
		Namespaces:  parseCsv(*nsFlag),
		Finalizers:  parseCsv(*fzFlag),
		Kinds:       parseCsv(*kindsFlag),
		Interactive: *interactive,
		DryRun:      *dryRun,
		Verbose:     *verbose,
		Timeout:     *timeout,
	}
}

// parseCsv splits a comma-separated string into a slice
func parseCsv(csv string) []string {
	if csv == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}
