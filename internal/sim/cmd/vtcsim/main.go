// Command vtcsim builds a project folder from a scenario of testdata/scenarios with the real vtc binary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/versatile-sh/vtc/internal/sim"
)

var errUsage = errors.New("usage: vtcsim list | vtcsim build <scenario> --out <dir> [--vtc <binary>] [--var name=value]")

type vars map[string]string

func (v vars) String() string { return "" }

func (v vars) Set(s string) error {
	k, val, ok := strings.Cut(s, "=")
	if !ok || k == "" {
		return errors.New("want name=value")
	}
	v[k] = val
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "vtcsim:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err := sim.Root(wd)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "list":
		names, err := sim.Names(sim.Scenarios(root))
		for _, n := range names {
			fmt.Println(n)
		}
		return err
	case "build":
		return build(ctx, root, args[1:])
	}
	return fmt.Errorf("unknown command %q; %w", args[0], errUsage)
}

func build(ctx context.Context, root string, args []string) error {
	fl := flag.NewFlagSet("build", flag.ContinueOnError)
	out := fl.String("out", "", "the project folder to create; missing or empty")
	bin := fl.String("vtc", "", "the vtc binary; default: build ./cmd/vtc")
	v := vars{}
	fl.Var(v, "var", "set a scenario variable, name=value; repeatable")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errUsage
	}
	name := args[0]
	if err := fl.Parse(args[1:]); err != nil {
		return err
	}
	if *out == "" || fl.NArg() > 0 {
		return errUsage
	}
	s, err := sim.Load(filepath.Join(sim.Scenarios(root), name+".yml"))
	if err != nil {
		return err
	}
	if *bin == "" {
		dir, err := os.MkdirTemp("", "vtcsim-bin-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		if *bin, err = sim.BuildVTC(ctx, root, dir); err != nil {
			return err
		}
	} else if *bin, err = filepath.Abs(*bin); err != nil {
		return err
	}
	res, err := sim.Build(ctx, s, sim.Options{Root: root, Out: *out, VTC: *bin, Env: os.Environ(), Vars: v, Log: os.Stderr})
	if err != nil {
		return err
	}
	fmt.Printf("%s: %d runs in %s\n", name, len(res.Runs), *out)
	return nil
}
