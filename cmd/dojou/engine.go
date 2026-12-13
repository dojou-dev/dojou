//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	api "github.com/dojou-dev/dojou/api/enginev1"
	"github.com/dojou-dev/dojou/internal/adapter/karukan"
	"github.com/dojou-dev/dojou/internal/adapter/mozc"
	"github.com/dojou-dev/dojou/internal/engine"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

var supportedEngines = []string{"mozc", "karukan"}
var engineUsage = `Manage conversion engines.

Usage: dojou engine [command]

  (no command)     Print the current engine name
  list             List engines (* marks the current engine)
  info [engine]    Show engine details
  use <engine>     Select an engine for the next start
  doctor [engine]  Check configuration and connectivity

Examples:
  dojou engine list
  dojou engine use karukan
  dojou engine doctor mozc

Supported engines: ` + strings.Join(supportedEngines, ", ")

func style(code, value string) string {
	if _, disabled := os.LookupEnv("NO_COLOR"); disabled || os.Getenv("TERM") == "dumb" {
		return value
	}
	if _, err := unix.IoctlGetTermios(int(os.Stdout.Fd()), unix.TIOCGETA); err != nil {
		return value
	}
	return "\033[" + code + "m" + value + "\033[0m"
}

func currentEngine(socket string, probe bool) (*api.Runtime, error) {
	if _, err := os.Stat(socket); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client := api.NewEngineClient(conn)
	if !probe {
		r, err := client.Snapshot(ctx, &emptypb.Empty{})
		if status.Code(err) != codes.Unimplemented {
			return r, err
		}
	}
	return client.Current(ctx, &emptypb.Empty{})
}

func inspectEngine(name string, detail bool, current *api.Runtime, cfg config) engine.Report {
	if current.GetName() != name {
		current = nil
	}
	if name == "karukan" {
		return karukan.Inspect(current)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return mozc.Inspect(ctx, detail, current, cfg.Engines.Mozc)
}

func printCurrentEngine(current *api.Runtime, err error) error {
	if err != nil {
		return fmt.Errorf("cannot query current engine: %w", err)
	}
	if current == nil {
		fmt.Println("none (dojou is stopped)")
		return nil
	}
	fmt.Println(current.Name)
	return nil
}

func runEngine(args []string, socket string) error {
	if len(args) == 0 {
		return printCurrentEngine(currentEngine(socket, false))
	}
	command := args[0]
	var valid bool
	switch command {
	case "help", "--help", "-h":
		fmt.Println(engineUsage)
		return nil
	case "list":
		valid = len(args) == 1
	case "info", "doctor":
		valid = len(args) <= 2
	case "use":
		valid = len(args) == 2
	}
	if !valid {
		return errors.New(engineUsage)
	}
	if len(args) == 2 && !slices.Contains(supportedEngines, args[1]) {
		return fmt.Errorf("unknown engine %q (choose %s)", args[1], strings.Join(supportedEngines, " or "))
	}
	current, rpcErr := currentEngine(socket, command == "doctor" || command == "info")
	path := configPath()
	if current.GetConfigPath() != "" {
		path = current.ConfigPath
	}
	if rpcErr != nil && command != "list" {
		fmt.Fprintln(os.Stderr, "Cannot query dojou. Current engine unknown. Check the service and daemon version.")
	}
	if command == "use" {
		return useEngine(path, args[1], current, rpcErr)
	}
	cfg, cfgErr := readConfig(path, false)
	if cfgErr == nil && !slices.Contains(supportedEngines, cfg.Engine) {
		cfgErr = fmt.Errorf("unsupported engine %q in %s", cfg.Engine, path)
	}
	if cfgErr != nil {
		fmt.Fprintln(os.Stderr, "Configuration error:", cfgErr)
	}
	if command == "list" {
		printEngines(current, cfg, cfgErr, rpcErr)
		return nil
	}
	name := current.GetName()
	if len(args) == 2 {
		name = args[1]
	} else if name != "" && !slices.Contains(supportedEngines, name) {
		return fmt.Errorf("unsupported daemon engine %q", name)
	}
	if name == "" {
		if cfgErr != nil {
			return errors.New("specify an engine or fix the configuration")
		}
		name = cfg.Engine
		fmt.Println("Using startup selection:", name)
	}
	install := installCommand(name)
	r := inspectEngine(name, true, current, cfg)
	if command == "info" {
		printEngineInfo(r, current, cfg, cfgErr, rpcErr, install)
		return nil
	}
	return doctor(r, path, install, cfgErr, rpcErr)
}

func installCommand(name string) string {
	return "brew install dojou-dev/tap/" + name + "-server-macos"
}

func useEngine(path, name string, current *api.Runtime, rpcErr error) error {
	var executable string
	switch name {
	case "mozc":
		executable = mozc.Executable()
	case "karukan":
		executable, _ = karukan.Executable()
	}
	if executable == "" {
		return fmt.Errorf("%s is not installed. Run: %s", name, installCommand(name))
	}
	changed, err := selectEngine(path, name)
	if err != nil {
		return err
	}
	switch {
	case changed:
		fmt.Println(style("32", "✓"), "Selected", style("1", name))
	case current.GetName() == name:
		fmt.Println(style("32", "✓"), "Already using", style("1", name))
	default:
		fmt.Println(style("32", "✓"), "Already selected", style("1", name))
	}
	fmt.Println(style("90", "  "+path))
	if name != current.GetName() {
		printApply(current, rpcErr)
	}
	return nil
}

func printApply(current *api.Runtime, rpcErr error) {
	switch {
	case rpcErr != nil:
		fmt.Println("\nCheck service status:\n  brew services info dojou")
	case current == nil:
		fmt.Println("\nStart dojou to apply:\n  brew services start dojou")
	default:
		fmt.Println("\nRestart to apply:\n  brew services restart dojou")
	}
}

func engineStatus(r engine.Report, current *api.Runtime) string {
	status := r.Status()
	if current.GetName() == r.Name && !r.Failed() {
		if r.Ready == nil {
			return style("33", "Unverified")
		}
		if current.GetCached() {
			return style("90", "Last known: "+status)
		}
	}
	switch status {
	case "ready":
		return style("32", "✓ Ready")
	case "error":
		return style("31", "✗ Error")
	case "not installed":
		return style("90", "Not installed")
	default:
		return "Installed"
	}
}

func printEngines(current *api.Runtime, cfg config, cfgErr, rpcErr error) {
	if rpcErr != nil {
		fmt.Println("Current engine: unknown")
	} else if current == nil {
		fmt.Println("dojou is stopped")
	} else if !slices.Contains(supportedEngines, current.Name) {
		fmt.Println("Current engine:", current.Name)
	}
	if cfgErr == nil && cfg.Engine != current.GetName() {
		fmt.Println("Next start:", style("1", cfg.Engine))
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "  ENGINE\tVERSION\tSTATUS")
	installed, selectedInstalled := false, false
	for _, name := range supportedEngines {
		r := inspectEngine(name, false, current, cfg)
		if r.Executable != "" {
			installed = true
			if name == cfg.Engine {
				selectedInstalled = true
			}
		}
		marker := " "
		if name == current.GetName() {
			marker = "*"
		}
		fmt.Fprintf(w, "%s %s\t%s\t%s\n", marker, name, r.Version, engineStatus(r, current))
	}
	w.Flush()
	if rpcErr != nil {
		printApply(current, rpcErr)
	} else if !installed && current == nil {
		fmt.Println("\nInstall a conversion engine:")
		for _, name := range supportedEngines {
			fmt.Println("  " + installCommand(name))
		}
	} else if cfgErr == nil && cfg.Engine != current.GetName() {
		if selectedInstalled {
			printApply(current, rpcErr)
		} else {
			fmt.Println("\nInstall the selected engine:\n  " + installCommand(cfg.Engine))
		}
	}
}

func printEngineInfo(r engine.Report, current *api.Runtime, cfg config, cfgErr, rpcErr error, install string) {
	name := r.Name
	fmt.Printf("%s %s\n\n", style("1", name), r.Version)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "  Status\t"+engineStatus(r, current))
	var selection []string
	if current.GetName() == name {
		selection = append(selection, "Current")
	}
	if cfgErr == nil && cfg.Engine == name {
		selection = append(selection, "Next start")
	}
	if len(selection) > 0 {
		fmt.Fprintln(w, "  Selection\t"+strings.Join(selection, ", "))
	} else if rpcErr == nil && cfgErr == nil {
		fmt.Fprintln(w, "  Selection\tNot selected")
	}
	if r.Executable != "" {
		fmt.Fprintln(w, "  Executable\t"+r.Executable)
	}
	for _, field := range r.Fields {
		fmt.Fprintf(w, "  %s\t%s\n", field.Label, field.Value)
	}
	w.Flush()
	for _, check := range r.Checks {
		if check.Failed() {
			fmt.Println(style("31", "✗ FAIL"), check.Message)
		}
	}
	if r.Executable == "" {
		fmt.Println("\nInstall with:", install)
	}
}

func doctor(r engine.Report, path, install string, cfgErr, rpcErr error) error {
	name := r.Name
	fmt.Printf("Checking %s...\n\n", style("1", name))
	if cfgErr != nil {
		r.Check("FAIL", "Fix dojou configuration: "+path)
	}
	if rpcErr != nil {
		r.Check("WARN", "Check dojou with: brew services info dojou")
	}
	if r.Executable == "" {
		r.Check("FAIL", "Executable missing. Run: "+install)
	} else {
		fmt.Println(style("32", "✓ PASS"), "Found", r.Executable)
	}
	warnings, failures := 0, 0
	for _, c := range r.Checks {
		var label string
		switch c.Level {
		case "PASS":
			label = style("32", "✓ PASS")
		case "WARN":
			label = style("33", "! WARN")
			warnings++
		case "FAIL":
			label = style("31", "✗ FAIL")
			failures++
		default:
			label = style("90", "– "+c.Level)
		}
		fmt.Println(label, c.Message)
	}
	fmt.Printf("\nWarnings: %d  Errors: %d\n", warnings, failures)
	if failures > 0 {
		return fmt.Errorf("%s checks failed", name)
	}
	if r.Ready == nil || r.Cached {
		fmt.Println("\nRuntime readiness unverified.")
	} else {
		fmt.Printf("\n%s is ready for input.\n", name)
	}
	return nil
}
