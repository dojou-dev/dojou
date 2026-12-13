//go:build darwin && arm64

package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/adrg/xdg"
	api "github.com/dojou-dev/dojou/api/enginev1"
	"github.com/dojou-dev/dojou/internal/engine"
)

func TestEngineSelection(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"# example\n[engines.mozc]\nlive_conversion=true\n", "engine = \"karukan\"\n# example\n[engines.mozc]\nlive_conversion=true\n"},
		{"  'engine' = 'mozc' # keep\r\n", "  'engine' = \"karukan\" # keep\r\n"},
		{"engine = \"mozc\"", "engine = \"karukan\""},
		{"engine = \"karukan\" # unchanged", "engine = \"karukan\" # unchanged"},
	} {
		edited, err := editSelection("config.toml", []byte(tc.input), "karukan")
		if err != nil || string(edited) != tc.want {
			t.Errorf("edit %q: %q, %v", tc.input, edited, err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if cfg, err := readConfig(path, false); err != nil || cfg.Engine != "mozc" {
		t.Fatal(cfg, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("inspection created a config file")
	}
	if _, err := selectEngine(path, "karukan"); err != nil {
		t.Fatal(err)
	}
	if cfg, err := readConfig(path, false); err != nil || cfg.Engine != "karukan" {
		t.Fatal(cfg, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, name := range []string{"mozc", "karukan", "mozc"} {
		wg.Go(func() {
			if _, err := selectEngine(link, name); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, err := os.Readlink(link); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(path, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("engine = ["), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := selectEngine(path, "mozc"); err == nil {
		t.Fatal("accepted invalid config")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "engine = [" {
		t.Fatal("invalid config overwritten")
	}
}

func TestEngineCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Cleanup(xdg.Reload)
	xdg.Reload()
	socket := filepath.Join(home, "absent.sock")
	run := func(args ...string) (string, error) {
		t.Helper()
		return captureEngineOutput(t, func() error { return runEngine(args, socket) })
	}
	if out, err := run("--help"); err != nil || !strings.Contains(out, "dojou engine use karukan") {
		t.Fatalf("help: %s %v", out, err)
	}
	if out, err := run(); err != nil || out != "none (dojou is stopped)\n" {
		t.Fatalf("offline engine: %s %v", out, err)
	}
	if out, err := run("list"); err != nil || strings.Contains(out, "* ") || !strings.Contains(out, "dojou is stopped") || !strings.Contains(out, "Next start: mozc") {
		t.Fatalf("offline list: %s %v", out, err)
	}
	if _, err := run("use", "unknown"); err == nil {
		t.Fatal("accepted unsupported engine")
	}
	if _, err := os.Stat(configPath()); !os.IsNotExist(err) {
		t.Fatal("unexpected config write")
	}
	binary := filepath.Join(home, "karukan-imserver")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home)
	profile := filepath.Join(home, "Library/Application Support/com.karukan.karukan-im")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "config.toml"), []byte("[broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := run("use", "karukan"); err != nil || !strings.Contains(out, "brew services start dojou") {
		t.Fatalf("use: %s %v", out, err)
	}
	if out, err := run("use", "karukan"); err != nil || !strings.Contains(out, "Already selected karukan") {
		t.Fatalf("repeat: %s %v", out, err)
	}
	for _, name := range []string{"mozc", "karukan"} {
		current := &api.Runtime{Name: name}
		out, err := captureEngineOutput(t, func() error {
			return useEngine(configPath(), "karukan", current, nil)
		})
		if err != nil || strings.Contains(out, "restart dojou") != (name == "mozc") ||
			strings.Contains(out, "Already using karukan") != (name == "karukan") {
			t.Fatalf("using %s: %s %v", name, out, err)
		}
	}
	if out, err := run("info"); err != nil || !strings.Contains(out, "Next start") {
		t.Fatalf("info: %s %v", out, err)
	}
	if out, err := run("doctor"); err == nil || !strings.Contains(out, "FAIL") || !strings.Contains(out, "Errors: 1") {
		t.Fatalf("doctor: %s %v", out, err)
	}
}

func TestEngineReport(t *testing.T) {
	r := engine.Report{Name: "karukan"}
	if r.Status() != "not installed" || doctor(r, "", "install", nil, nil) == nil {
		t.Fatal("missing executable")
	}
	r.Executable = "karukan-imserver"
	r.Check("WARN", "dictionary missing")
	if r.Status() != "installed" || doctor(r, "", "install", nil, nil) != nil {
		t.Fatal("warning blocked use")
	}
	r.Check("FAIL", "missing model")
	if r.Status() != "error" || doctor(r, "", "install", nil, nil) == nil {
		t.Fatal("diagnosis missed error")
	}
}

func captureEngineOutput(t *testing.T, run func() error) (string, error) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	original := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = original }()
	err = run()
	data, readErr := os.ReadFile(file.Name())
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(data), "\033[") {
		t.Fatal("ANSI escape in redirected output")
	}
	return string(data), err
}

func TestEngineListCurrent(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	ready := true
	current := &api.Runtime{Name: "mozc", Ready: &ready, Cached: true}
	out, err := captureEngineOutput(t, func() error {
		return printCurrentEngine(current, nil)
	})
	if err != nil || out != "mozc\n" {
		t.Fatal(out, err)
	}
	out, err = captureEngineOutput(t, func() error {
		printEngines(current, config{Engine: "mozc"}, nil, nil)
		return nil
	})
	if err != nil || strings.Contains(out, "Current engine:") || !strings.Contains(out, "\n* mozc ") || strings.Contains(out, "* karukan") || strings.Contains(out, "Next start:") || !strings.Contains(out, "Last known: ready") {
		t.Fatal(out, err)
	}
	current.Cached = false
	r := engine.Report{Name: "mozc", Ready: &ready}
	if got := engineStatus(r, current); got != "✓ Ready" {
		t.Fatal(got)
	}
	r.Ready = nil
	if got := engineStatus(r, current); got != "Unverified" {
		t.Fatal(got)
	}
}
