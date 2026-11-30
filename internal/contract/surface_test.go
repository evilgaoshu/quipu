package contract

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/evilgaoshu/quipu/internal/cli"
	"github.com/evilgaoshu/quipu/internal/mcpserver"
)

// ---- MCP tools ----

type toolSnapshot struct {
	Name         string `json:"name"`
	Title        string `json:"title,omitempty"`
	ReadOnly     bool   `json:"read_only,omitempty"`
	InputSchema  any    `json:"input_schema"`
	OutputSchema any    `json:"output_schema,omitempty"`
}

// TestMCPToolsGolden snapshots every MCP tool's name and its input and
// output JSON Schemas (testdata/mcp-tools.golden.json).
func TestMCPToolsGolden(t *testing.T) {
	ctx := context.Background()
	srv := mcpserver.NewServer(newApp(t))
	ct, st := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "contract", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	var tools []toolSnapshot
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		snap := toolSnapshot{Name: tool.Name, Title: tool.Title, InputSchema: normalize(t, tool.InputSchema), OutputSchema: normalize(t, tool.OutputSchema)}
		if tool.Annotations != nil {
			snap.ReadOnly = tool.Annotations.ReadOnlyHint
		}
		tools = append(tools, snap)
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	if len(tools) == 0 {
		t.Fatal("no MCP tools registered")
	}

	golden(t, "mcp-tools.golden.json", tools, func(old []byte) []string {
		var prev []toolSnapshot
		_ = json.Unmarshal(old, &prev)
		cur := map[string]toolSnapshot{}
		for _, tl := range tools {
			cur[tl.Name] = tl
		}
		var br []string
		for _, p := range prev {
			c, ok := cur[p.Name]
			if !ok {
				br = append(br, "tool removed: "+p.Name)
				continue
			}
			br = append(br, schemaBreaks(p.Name+" input", asMap(p.InputSchema), asMap(c.InputSchema), true)...)
			br = append(br, schemaBreaks(p.Name+" output", asMap(p.OutputSchema), asMap(c.OutputSchema), false)...)
		}
		return br
	})
}

// normalize round-trips a schema through JSON so it compares as plain data.
func normalize(t *testing.T, v any) any {
	t.Helper()
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// schemaBreaks lists incompatible changes from old to cur: removed
// properties, changed types and (for inputs) newly required properties.
func schemaBreaks(path string, old, cur map[string]any, input bool) []string {
	if old == nil {
		return nil
	}
	if cur == nil {
		return []string{path + ": schema removed"}
	}
	var br []string
	if fmt.Sprint(old["type"]) != fmt.Sprint(cur["type"]) {
		br = append(br, fmt.Sprintf("%s: type %v changed to %v", path, old["type"], cur["type"]))
	}
	op, cp := asMap(old["properties"]), asMap(cur["properties"])
	for name, ov := range op {
		cv, ok := cp[name]
		if !ok {
			br = append(br, fmt.Sprintf("%s.%s: property removed", path, name))
			continue
		}
		br = append(br, schemaBreaks(path+"."+name, asMap(ov), asMap(cv), input)...)
	}
	if oi, ci := asMap(old["items"]), asMap(cur["items"]); oi != nil {
		br = append(br, schemaBreaks(path+"[]", oi, ci, input)...)
	}
	if input {
		was := map[string]bool{}
		if req, ok := old["required"].([]any); ok {
			for _, r := range req {
				was[fmt.Sprint(r)] = true
			}
		}
		if req, ok := cur["required"].([]any); ok {
			for _, r := range req {
				if !was[fmt.Sprint(r)] {
					br = append(br, fmt.Sprintf("%s.%v: became required", path, r))
				}
			}
		}
	}
	sort.Strings(br)
	return br
}

// ---- CLI ----

type flagSnapshot struct {
	Name       string `json:"name"`
	Shorthand  string `json:"shorthand,omitempty"`
	Type       string `json:"type"`
	Default    string `json:"default,omitempty"`
	Persistent bool   `json:"persistent,omitempty"`
}

type commandSnapshot struct {
	Path    string         `json:"path"`
	Use     string         `json:"use"`
	Aliases []string       `json:"aliases,omitempty"`
	Hidden  bool           `json:"hidden,omitempty"`
	Flags   []flagSnapshot `json:"flags,omitempty"`
}

// TestCLICommandTreeGolden snapshots every command, its usage line and its
// flags (testdata/cli-commands.golden.json).
func TestCLICommandTreeGolden(t *testing.T) {
	var cmds []commandSnapshot
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		snap := commandSnapshot{Path: c.CommandPath(), Use: c.Use, Aliases: c.Aliases, Hidden: c.Hidden}
		add := func(fs *pflag.FlagSet, persistent bool) {
			fs.VisitAll(func(f *pflag.Flag) {
				snap.Flags = append(snap.Flags, flagSnapshot{Name: f.Name, Shorthand: f.Shorthand, Type: f.Value.Type(),
					Default: f.DefValue, Persistent: persistent})
			})
		}
		add(c.LocalNonPersistentFlags(), false)
		add(c.PersistentFlags(), true)
		sort.Slice(snap.Flags, func(i, j int) bool { return snap.Flags[i].Name < snap.Flags[j].Name })
		cmds = append(cmds, snap)
		subs := c.Commands()
		sort.Slice(subs, func(i, j int) bool { return subs[i].Name() < subs[j].Name() })
		for _, s := range subs {
			if s.Name() == "help" || s.Name() == "completion" {
				continue
			}
			walk(s)
		}
	}
	walk(cli.NewRoot())

	golden(t, "cli-commands.golden.json", cmds, func(old []byte) []string {
		var prev []commandSnapshot
		_ = json.Unmarshal(old, &prev)
		cur := map[string]commandSnapshot{}
		for _, c := range cmds {
			cur[c.Path] = c
		}
		var br []string
		for _, p := range prev {
			c, ok := cur[p.Path]
			if !ok {
				br = append(br, "command removed: "+p.Path)
				continue
			}
			flags := map[string]flagSnapshot{}
			for _, f := range c.Flags {
				flags[f.Name] = f
			}
			for _, pf := range p.Flags {
				cf, ok := flags[pf.Name]
				switch {
				case !ok:
					br = append(br, fmt.Sprintf("%s: flag --%s removed", p.Path, pf.Name))
				case cf.Type != pf.Type:
					br = append(br, fmt.Sprintf("%s: flag --%s type %s changed to %s", p.Path, pf.Name, pf.Type, cf.Type))
				case pf.Shorthand != "" && cf.Shorthand != pf.Shorthand:
					br = append(br, fmt.Sprintf("%s: flag --%s shorthand -%s changed", p.Path, pf.Name, pf.Shorthand))
				}
			}
			for _, a := range p.Aliases {
				if !strings.Contains(" "+strings.Join(c.Aliases, " ")+" ", " "+a+" ") {
					br = append(br, fmt.Sprintf("%s: alias %s removed", p.Path, a))
				}
			}
		}
		return br
	})
}
