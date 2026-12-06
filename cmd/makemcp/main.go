// Command makemcp serves selected make targets of one Makefile as MCP tools.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `makemcp serves selected make targets of one Makefile as MCP tools over HTTP.

Usage:
  MAKEMCP_TOKEN=<secret> makemcp <dir|makefile> [options]   serve
  makemcp check   <dir|makefile>                            validate tags, schemas and recipes
  makemcp list    <dir|makefile> [--json]                   print the tools that would be exposed
  makemcp approve <dir|makefile> [--yes]                    record the Makefile hash for --pin hash
  makemcp version

Options:
  --port N                 TCP port (default 5858)
  --bind ADDR              interface address (default 0.0.0.0)
  --pin hash|committed|working
                           how the approved Makefile is sourced (default hash)
  --tls-cert F --tls-key F serve HTTPS
  --allow-origin URL       accept this Origin header (repeatable)
  --sandbox auto|bwrap|none
                           enforcement backend for network and read-only tags (default auto)
  --default-network host|none
                           network policy for targets without mcp-network (default host)
  --allow-unenforced       expose tools whose sandbox limits cannot be enforced
  --log F                  write the run log to F (default stderr)
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if !errors.Is(err, errReported) {
			fmt.Fprintln(os.Stderr, "makemcp:", err)
		}
		os.Exit(1)
	}
}

// errReported marks a failure whose details were already printed.
var errReported = errors.New("reported")

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errReported
	}
	cmd, rest := "serve", args
	switch args[0] {
	case "check", "list", "approve":
		cmd, rest = args[0], args[1:]
	case "version", "--version", "-version":
		fmt.Fprintln(stdout, "makemcp", version)
		return nil
	case "help", "--help", "-h", "-help":
		fmt.Fprint(stdout, usage)
		return nil
	}

	o := &options{}
	fs := o.flagSet(stderr)
	path, err := parseArgs(fs, rest)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	switch cmd {
	case "check":
		return runCheck(o, path, stdout)
	case "list":
		return runList(o, path, stdout)
	case "approve":
		return runApprove(o, path, os.Stdin, stdout)
	}
	return runServe(o, path, stderr)
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

type options struct {
	port            int
	bind            string
	pin             string
	sandbox         string
	defaultNetwork  string
	allowUnenforced bool
	tlsCert, tlsKey string
	allowOrigins    multiFlag
	logFile         string
	asJSON          bool
	yes             bool
}

func (o *options) flagSet(out io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("makemcp", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.Usage = func() { fmt.Fprint(out, usage) }
	fs.IntVar(&o.port, "port", 5858, "")
	fs.StringVar(&o.bind, "bind", "0.0.0.0", "")
	fs.StringVar(&o.pin, "pin", "hash", "")
	fs.StringVar(&o.sandbox, "sandbox", "auto", "")
	fs.StringVar(&o.defaultNetwork, "default-network", "host", "")
	fs.BoolVar(&o.allowUnenforced, "allow-unenforced", false, "")
	fs.StringVar(&o.tlsCert, "tls-cert", "", "")
	fs.StringVar(&o.tlsKey, "tls-key", "", "")
	fs.Var(&o.allowOrigins, "allow-origin", "")
	fs.StringVar(&o.logFile, "log", "", "")
	fs.BoolVar(&o.asJSON, "json", false, "")
	fs.BoolVar(&o.yes, "yes", false, "")
	return fs
}

// parseArgs lets the path appear before, between or after the flags.
func parseArgs(fs *flag.FlagSet, args []string) (string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return "", err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) != 1 {
		return "", errors.New("expected exactly one <dir|makefile> argument")
	}
	return pos[0], nil
}
