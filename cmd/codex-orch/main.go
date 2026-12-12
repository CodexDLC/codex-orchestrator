package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"codex-orchestrator/internal/core"
	"codex-orchestrator/internal/engine"
	"codex-orchestrator/internal/install"
)

func usage(out io.Writer) {
	fmt.Fprintln(out, "Usage: codex-orch <install|sync|models|doctor|uninstall|hook> [options]")
}
func run(args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) == 0 {
		usage(errOut)
		return 2
	}
	if args[0] == "--help" || args[0] == "-h" {
		usage(out)
		return 0
	}
	if args[0] == "--version" || args[0] == "-V" {
		fmt.Fprintf(out, "codex-orch %s\n", core.Version)
		return 0
	}
	command := args[0]
	switch command {
	case "install", "sync", "models", "doctor", "uninstall", "hook":
	default:
		usage(errOut)
		return 2
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(errOut)
	var opts install.Options
	fs.StringVar(&opts.Home, "codex-home", "", "Codex home directory")
	if command == "install" || command == "sync" || command == "models" || command == "doctor" {
		fs.StringVar(&opts.ModelsCache, "models-cache", "", "Explicit models cache file")
	}
	if command == "install" || command == "sync" {
		fs.BoolVar(&opts.Yes, "yes", false, "Non-interactive mode")
		fs.BoolVar(&opts.Yes, "y", false, "Non-interactive mode")
		fs.StringVar(&opts.Language, "lang", "", "Language en or ru")
		fs.BoolVar(&opts.Force, "force", false, "Overwrite a conflicting regular agent file")
	}
	if command == "sync" {
		fs.BoolVar(&opts.Interactive, "interactive", false, "Select models interactively")
		fs.BoolVar(&opts.Interactive, "i", false, "Select models interactively")
	}
	if err := fs.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(errOut, "Unexpected arguments", fs.Args())
		return 2
	}
	paths, err := core.Resolve(opts.Home)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	opts.Input = in
	opts.Output = out
	switch command {
	case "hook":
		return engine.Run(paths, in, out, errOut)
	case "install":
		err = install.Configure(paths, opts, false)
	case "sync":
		err = install.Configure(paths, opts, true)
	case "uninstall":
		err = install.Uninstall(paths, out)
	case "models":
		err = install.Models(paths, opts)
	case "doctor":
		err = install.Doctor(paths, opts)
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}
func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }
