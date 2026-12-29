// Command gitsite publishes selected bare git repositories as a static site.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
)

const usage = `usage:
  gitsite build   -config projects.json -out DIR [-root DIR]
  gitsite publish -config projects.json -state DIR [-root DIR] [-force]
  gitsite serve   -out DIR [-static DIR]... [-addr HOST:PORT]`

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:]); err != nil {
		log.Fatal("gitsite: ", err)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	switch cmd {
	case "build", "publish":
		config := fs.String("config", "projects.json", "project list")
		root := fs.String("root", "", "override git_root from the config")
		var out, state *string
		var force *bool
		if cmd == "build" {
			out = fs.String("out", "", "output directory (replaced on success)")
		} else {
			state = fs.String("state", "", "state directory")
			force = fs.Bool("force", false, "deploy even if nothing changed")
		}
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		cfg, err := loadConfig(*config, *root)
		if err != nil {
			return err
		}
		if cmd == "build" {
			if *out == "" {
				return errors.New("build: -out is required")
			}
			return build(cfg, *out)
		}
		if *state == "" {
			return errors.New("publish: -state is required")
		}
		return publish(cfg, *state, *force)
	case "serve":
		out := fs.String("out", "", "built site")
		addr := fs.String("addr", "localhost:8000", "listen address")
		var static dirList
		fs.Var(&static, "static", "extra directory for files not in the site, such as blog CSS (repeatable)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" {
			return errors.New("serve: -out is required")
		}
		return serve(*addr, append([]string{*out}, static...))
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, usage)
}
