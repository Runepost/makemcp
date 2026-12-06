package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/runepost/makemcp/internal/gateway"
	"github.com/runepost/makemcp/internal/makefile"
	"github.com/runepost/makemcp/internal/pin"
	"github.com/runepost/makemcp/internal/sandbox"
)

// load resolves and parses the Makefile and builds the tool set.
func load(o *options, path string) (*makefile.Parsed, []*gateway.Tool, error) {
	src, err := makefile.Resolve(path)
	if err != nil {
		return nil, nil, err
	}
	parsed, err := makefile.Load(src)
	if err != nil {
		return nil, nil, err
	}
	sb, err := sandbox.Select(o.sandbox)
	if err != nil {
		// check, list and approve still work without bubblewrap; treat the
		// tools as unenforceable instead of failing.
		if o.sandbox != "bwrap" {
			return nil, nil, err
		}
		sb, _ = sandbox.Select("none")
	}
	return parsed, gateway.Describe(parsed, sb, o.defaultNetwork, o.allowUnenforced), nil
}

func runCheck(o *options, path string, out io.Writer) error {
	parsed, tools, err := load(o, path)
	if err != nil {
		return err
	}
	for _, p := range parsed.Problems {
		fmt.Fprintln(out, p)
	}
	for _, t := range tools {
		if t.Hidden != "" {
			fmt.Fprintf(out, "%s:%d: warning: target %q is hidden: %s\n", parsed.Source.Rel(), t.Line, t.Name, t.Hidden)
		}
	}
	if parsed.HasErrors() {
		return errReported
	}
	fmt.Fprintf(out, "ok: %d tagged target(s) in %s\n", len(tools), parsed.File)
	return nil
}

func runList(o *options, path string, out io.Writer) error {
	parsed, tools, err := load(o, path)
	if err != nil {
		return err
	}
	if parsed.HasErrors() {
		for _, p := range parsed.Problems {
			fmt.Fprintln(out, p)
		}
		return errReported
	}
	if o.asJSON {
		list := []map[string]any{}
		for _, t := range tools {
			e := map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema(), "exposed": t.Hidden == ""}
			if t.Hidden != "" {
				e["hidden_reason"] = t.Hidden
			}
			list = append(list, e)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	if len(tools) == 0 {
		fmt.Fprintln(out, "no tagged targets")
		return nil
	}
	for _, t := range tools {
		fmt.Fprintf(out, "%s\t%s\n", t.Name, t.Description)
		for _, a := range t.Args {
			fmt.Fprintf(out, "    %s\n", describeArg(a))
		}
		if f := flags(t); f != "" {
			fmt.Fprintf(out, "    [%s]\n", f)
		}
		if t.Hidden != "" {
			fmt.Fprintf(out, "    HIDDEN: %s\n", t.Hidden)
		}
	}
	return nil
}

func describeArg(a *makefile.Arg) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", a.Name, a.Type)
	switch a.Type {
	case makefile.TypeInt:
		fmt.Fprintf(&b, " %d..%d", a.Min, a.Max)
	case makefile.TypeEnum:
		fmt.Fprintf(&b, " %s", strings.Join(a.Enum, "|"))
	case makefile.TypeString:
		fmt.Fprintf(&b, " /%s/", a.Pattern)
	}
	switch {
	case a.Default != nil:
		fmt.Fprintf(&b, " default=%s", *a.Default)
	case a.Optional:
		b.WriteString(" optional")
	default:
		b.WriteString(" required")
	}
	if a.Description != "" {
		fmt.Fprintf(&b, " -- %s", a.Description)
	}
	return b.String()
}

func flags(t *gateway.Tool) string {
	var f []string
	if t.Danger {
		f = append(f, "danger")
	}
	if t.ReadOnly {
		f = append(f, "readonly")
	}
	f = append(f, "network="+t.Network, fmt.Sprintf("timeout=%ds", int(t.Timeout.Seconds())))
	return strings.Join(f, " ")
}

func runApprove(o *options, path string, in io.Reader, out io.Writer) error {
	parsed, tools, err := load(o, path)
	if err != nil {
		return err
	}
	if parsed.HasErrors() {
		for _, p := range parsed.Problems {
			fmt.Fprintln(out, p)
		}
		return fmt.Errorf("refusing to approve a Makefile with errors; run makemcp check")
	}
	store, err := pin.DefaultStore()
	if err != nil {
		return err
	}
	prev, had, err := store.Get(parsed.File)
	if err != nil {
		return err
	}

	var names []string
	fmt.Fprintf(out, "Makefile: %s\nTools:\n", parsed.File)
	for _, t := range tools {
		names = append(names, t.Name)
		state := ""
		if t.Danger {
			state += " [danger]"
		}
		if t.Hidden != "" {
			state += " [hidden]"
		}
		fmt.Fprintf(out, "  %s%s  %s\n", t.Name, state, t.Description)
	}
	sort.Strings(names)

	if had {
		fmt.Fprintln(out, "Changes since the last approval:")
		changed := pin.Changed(recordFiles(prev), parsed.Files)
		added, removed := diffNames(prev.Tools, names)
		if len(changed) == 0 {
			fmt.Fprintln(out, "  none (already approved)")
		}
		for _, c := range changed {
			fmt.Fprintf(out, "  changed file: %s\n", c)
		}
		for _, n := range added {
			fmt.Fprintf(out, "  + tool %s\n", n)
		}
		for _, n := range removed {
			fmt.Fprintf(out, "  - tool %s\n", n)
		}
	} else {
		fmt.Fprintln(out, "No previous approval recorded.")
	}
	fmt.Fprintf(out, "Pinned files:\n")
	for _, f := range parsed.Files {
		if f.Absent {
			fmt.Fprintf(out, "  %s (absent)\n", f.Rel)
		} else {
			fmt.Fprintf(out, "  %s  %s\n", f.Hash[:12], f.Rel)
		}
	}

	if !o.yes {
		fmt.Fprint(out, "Approve this Makefile? [y/N] ")
		line, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			return fmt.Errorf("not approved")
		}
	}
	if err := store.Put(parsed.File, pin.NewRecord(parsed.Files, names)); err != nil {
		return err
	}
	fmt.Fprintf(out, "Approved. Record stored in %s\nSend SIGHUP to a running makemcp to reload.\n", store.Path)
	return nil
}

func recordFiles(r pin.Record) []makefile.FileState {
	var fs []makefile.FileState
	for rel, h := range r.Files {
		f := makefile.FileState{Rel: rel, Hash: h}
		if h == "-" {
			f.Hash, f.Absent = "", true
		}
		fs = append(fs, f)
	}
	return fs
}

func diffNames(old, cur []string) (added, removed []string) {
	o, c := map[string]bool{}, map[string]bool{}
	for _, n := range old {
		o[n] = true
	}
	for _, n := range cur {
		c[n] = true
		if !o[n] {
			added = append(added, n)
		}
	}
	for _, n := range old {
		if !c[n] {
			removed = append(removed, n)
		}
	}
	return added, removed
}
