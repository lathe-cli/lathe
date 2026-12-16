package overlay

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type Override struct {
	Use           string                   `yaml:"use"`
	Match         OperationMatch           `yaml:"match"`
	Aliases       []string                 `yaml:"aliases"`
	Shortcuts     []Shortcut               `yaml:"shortcuts"`
	Short         string                   `yaml:"short"`
	Long          string                   `yaml:"long"`
	Example       string                   `yaml:"example"`
	Examples      []Example                `yaml:"examples"`
	Group         string                   `yaml:"group"`
	Hidden        *bool                    `yaml:"hidden"`
	Ignore        bool                     `yaml:"ignore"`
	Params        map[string]ParamOverride `yaml:"params"`
	Notes         []string                 `yaml:"notes"`
	Prerequisites []string                 `yaml:"prerequisites"`
	KnownErrors   []KnownError             `yaml:"known_errors"`
	Mutation      string                   `yaml:"mutation"`
	SearchTerms   []string                 `yaml:"search_terms"`
	Body          *BodyOverride            `yaml:"body"`
	Output        *OutputOverride          `yaml:"output"`
	Context       *ContextOverride         `yaml:"context"`
}

type ContextOverride struct {
	SetOnSuccess *ContextSetOnSuccess `yaml:"set_on_success"`
}

type ContextSetOnSuccess struct {
	Name      string `yaml:"name"`
	FromParam string `yaml:"from_param"`
}

type BodyOverride struct {
	Flags         BodyFlagsSpec          `yaml:"flags"`
	EmptyObject   *bool                  `yaml:"empty_object"`
	RuntimeSchema *RuntimeSchemaOverride `yaml:"runtime_schema"`
}

type BodyFlagsSpec struct {
	Set     bool
	Enabled bool
	Paths   []string
}

func BodyFlagsEnabled(enabled bool) BodyFlagsSpec {
	return BodyFlagsSpec{Set: true, Enabled: enabled}
}

func BodyFlagsPaths(paths ...string) BodyFlagsSpec {
	return BodyFlagsSpec{Set: true, Enabled: true, Paths: append([]string(nil), paths...)}
}

func (b *BodyFlagsSpec) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		var enabled bool
		if err := value.Decode(&enabled); err != nil {
			return fmt.Errorf("body.flags must be a boolean or a list of body path patterns")
		}
		*b = BodyFlagsSpec{Set: true, Enabled: enabled}
		return nil
	case yaml.SequenceNode:
		var paths []string
		if err := value.Decode(&paths); err != nil {
			return fmt.Errorf("body.flags path list: %w", err)
		}
		if len(paths) == 0 {
			return fmt.Errorf("body.flags path list must not be empty")
		}
		for i, p := range paths {
			if p == "" || strings.TrimSpace(p) != p {
				return fmt.Errorf("body.flags[%d] must be a non-empty trimmed path pattern", i)
			}
		}
		*b = BodyFlagsSpec{Set: true, Enabled: true, Paths: paths}
		return nil
	default:
		return fmt.Errorf("body.flags must be a boolean or a list of body path patterns")
	}
}

type RuntimeSchemaOverride struct {
	OperationID  string            `yaml:"operation_id"`
	ResponsePath string            `yaml:"response_path"`
	Params       map[string]string `yaml:"params"`
}

type OutputOverride struct {
	DefaultColumns   []string                        `yaml:"default_columns"`
	ColumnLabels     map[string]string               `yaml:"column_labels"`
	ColumnFormats    map[string]ColumnFormatOverride `yaml:"column_formats"`
	ColumnAlignments map[string]string               `yaml:"column_alignments"`
	Streaming        *StreamingOverride              `yaml:"streaming"`
}

type ColumnFormatOverride struct {
	Preset            string   `yaml:"preset"`
	Kind              string   `yaml:"kind"`
	Currency          string   `yaml:"currency"`
	Unit              string   `yaml:"unit"`
	Units             []string `yaml:"units"`
	Base              int      `yaml:"base"`
	Precision         *int     `yaml:"precision"`
	SourceScale       int      `yaml:"source_scale"`
	Grouping          bool     `yaml:"grouping"`
	MinFractionDigits int      `yaml:"min_fraction_digits"`
	MaxFractionDigits int      `yaml:"max_fraction_digits"`
}

type rawColumnFormatOverride struct {
	Preset            string   `yaml:"preset"`
	Kind              string   `yaml:"kind"`
	Currency          string   `yaml:"currency"`
	Unit              string   `yaml:"unit"`
	Units             []string `yaml:"units"`
	Base              int      `yaml:"base"`
	Precision         *int     `yaml:"precision"`
	SourceScale       int      `yaml:"source_scale"`
	Grouping          bool     `yaml:"grouping"`
	MinFractionDigits int      `yaml:"min_fraction_digits"`
	MaxFractionDigits int      `yaml:"max_fraction_digits"`
}

func (c *ColumnFormatOverride) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		var preset string
		if err := value.Decode(&preset); err != nil {
			return fmt.Errorf("column format preset must be a string")
		}
		if strings.TrimSpace(preset) == "" {
			return fmt.Errorf("column format preset must not be empty")
		}
		*c = ColumnFormatOverride{Preset: preset}
		return nil
	case yaml.MappingNode:
		rawBytes, err := yaml.Marshal(value)
		if err != nil {
			return err
		}
		var raw rawColumnFormatOverride
		dec := yaml.NewDecoder(bytes.NewReader(rawBytes))
		dec.KnownFields(true)
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		*c = ColumnFormatOverride(raw)
		return nil
	default:
		return fmt.Errorf("column format must be a preset name or mapping")
	}
}

type StreamingOverride struct {
	Data          string         `yaml:"data"`
	EventNamePath string         `yaml:"event_name_path"`
	Collect       *StreamCollect `yaml:"collect"`
	Live          *StreamLive    `yaml:"live"`
}

type StreamCollect struct {
	RequireStop bool              `yaml:"require_stop"`
	StopEvents  []string          `yaml:"stop_events"`
	PauseEvents []string          `yaml:"pause_events"`
	ErrorEvents []string          `yaml:"error_events"`
	Fields      []StreamFieldRule `yaml:"fields"`
}

type StreamFieldRule struct {
	Events []string `yaml:"events"`
	From   string   `yaml:"from"`
	Value  string   `yaml:"value"`
	To     string   `yaml:"to"`
	Reduce string   `yaml:"reduce"`
}

type StreamLive struct {
	Events []string `yaml:"events"`
	From   string   `yaml:"from"`
}

type OperationMatch struct {
	Method string `yaml:"method"`
	Path   string `yaml:"path"`
}

type Example struct {
	Summary          string             `yaml:"summary"`
	Command          string             `yaml:"command"`
	BodyShape        map[string]any     `yaml:"body_shape"`
	OutputHints      ExampleOutputHints `yaml:"output_hints"`
	FollowUpCommands []string           `yaml:"follow_up_commands"`
}

type ExampleOutputHints struct {
	IDPath   string `yaml:"id_path"`
	ListPath string `yaml:"list_path"`
}

type Shortcut struct {
	Scope  string            `yaml:"scope"`
	Body   yaml.Node         `yaml:"body"`
	Use    string            `yaml:"use"`
	Params map[string]string `yaml:"params"`
}

type Resolve struct {
	OperationID string `yaml:"operation_id"`
	QueryParam  string `yaml:"query_param"`
	ListPath    string `yaml:"list_path"`
	MatchField  string `yaml:"match_field"`
	ValueField  string `yaml:"value_field"`
}

type ParamOverride struct {
	Resolve    *Resolve `yaml:"resolve"`
	Flag       string   `yaml:"flag"`
	Argument   string   `yaml:"argument"`
	Help       string   `yaml:"help"`
	Required   bool     `yaml:"required"`
	Default    string   `yaml:"default"`
	Hidden     bool     `yaml:"hidden"`
	Deprecated bool     `yaml:"deprecated"`
	Context    string   `yaml:"context"`
}

type KnownError struct {
	Status int    `yaml:"status"`
	Cause  string `yaml:"cause"`
}

type GroupOverride struct {
	Short string `yaml:"short"`
}

type Module struct {
	Defaults Defaults                        `yaml:"defaults"`
	Formats  map[string]ColumnFormatOverride `yaml:"formats"`
	Groups   map[string]GroupOverride        `yaml:"groups"`
	Commands map[string]Override             `yaml:"commands"`
}

type Defaults struct {
	Pagination *PaginationDefaults       `yaml:"pagination"`
	Commands   []CommandDefaultsOverride `yaml:"commands"`
}

type CommandDefaultsOverride struct {
	MatchCommands []string      `yaml:"match_commands"`
	Mutation      string        `yaml:"mutation"`
	Body          *BodyOverride `yaml:"body"`
}

type PaginationDefaults struct {
	MatchCommands []string          `yaml:"match_commands"`
	Params        map[string]string `yaml:"params"`
}

func LoadDir(dir string) (map[string]Module, error) {
	out := map[string]Module{}
	if dir == "" {
		return out, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, fmt.Errorf("overlay: read dir %s: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, fmt.Errorf("overlay: read %s: %w", path, rerr)
		}
		mod, err := ParseModule(data)
		if err != nil {
			return nil, fmt.Errorf("overlay: parse %s: %w", path, err)
		}
		module := strings.TrimSuffix(e.Name(), ".yaml")
		out[module] = mod
	}
	return out, nil
}

func ParseModule(data []byte) (Module, error) {
	preprocessed, err := preprocessOverlayYAML(data)
	if err != nil {
		return Module{}, err
	}
	var mod Module
	if len(bytes.TrimSpace(preprocessed)) > 0 {
		decoder := yaml.NewDecoder(bytes.NewReader(preprocessed))
		decoder.KnownFields(true)
		if yerr := decoder.Decode(&mod); yerr != nil && !errors.Is(yerr, io.EOF) {
			return Module{}, yerr
		}
	}
	if err := validateExplicitGroups(preprocessed, mod); err != nil {
		return Module{}, err
	}
	return mod, nil
}

const (
	maxOverlayExpandedNodes = 100000
	maxOverlayExpandDepth   = 64
)

type yamlExpandBudget struct {
	remaining int
}

func preprocessOverlayYAML(data []byte) ([]byte, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("expected one YAML document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	if root.Kind == yaml.MappingNode {
		filtered := make([]*yaml.Node, 0, len(root.Content))
		for i := 0; i+1 < len(root.Content); i += 2 {
			key := root.Content[i]
			val := root.Content[i+1]
			if key.Kind == yaml.ScalarNode && strings.HasPrefix(key.Value, "x-") {
				continue
			}
			filtered = append(filtered, key, val)
		}
		root.Content = filtered
	}
	budget := &yamlExpandBudget{remaining: maxOverlayExpandedNodes}
	expanded, err := expandYAMLNode(root, map[*yaml.Node]bool{}, budget, 0)
	if err != nil {
		return nil, err
	}
	doc.Content[0] = expanded
	return yaml.Marshal(&doc)
}

func expandYAMLNode(node *yaml.Node, stack map[*yaml.Node]bool, budget *yamlExpandBudget, depth int) (*yaml.Node, error) {
	if node == nil {
		return nil, nil
	}
	if depth > maxOverlayExpandDepth {
		return nil, fmt.Errorf("YAML alias expansion exceeds maximum nesting depth %d", maxOverlayExpandDepth)
	}
	budget.remaining--
	if budget.remaining < 0 {
		return nil, fmt.Errorf("YAML alias expansion exceeds maximum node limit %d", maxOverlayExpandedNodes)
	}
	if node.Kind == yaml.AliasNode {
		if node.Alias == nil {
			return nil, fmt.Errorf("unresolved YAML alias %q", node.Value)
		}
		if stack[node.Alias] {
			return nil, fmt.Errorf("cyclic YAML alias %q", node.Value)
		}
		stack[node.Alias] = true
		cloned, err := expandYAMLNode(node.Alias, stack, budget, depth+1)
		delete(stack, node.Alias)
		return cloned, err
	}
	copied := *node
	copied.Anchor = ""
	copied.Alias = nil
	if node.Kind == yaml.MappingNode {
		explicit := map[string]bool{}
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i]
			if k.Kind == yaml.ScalarNode && k.Tag != "!!merge" {
				explicit[k.Value] = true
			}
		}
		out := make([]*yaml.Node, 0, len(node.Content))
		added := map[string]bool{}
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i]
			v := node.Content[i+1]
			if k.Kind == yaml.ScalarNode && (k.Tag == "!!merge" || k.Value == "<<") {
				expandedVal, err := expandYAMLNode(v, stack, budget, depth+1)
				if err != nil {
					return nil, err
				}
				var sources []*yaml.Node
				switch expandedVal.Kind {
				case yaml.MappingNode:
					sources = []*yaml.Node{expandedVal}
				case yaml.SequenceNode:
					sources = expandedVal.Content
				default:
					return nil, fmt.Errorf("YAML merge key requires a mapping or sequence of mappings")
				}
				for _, src := range sources {
					if src.Kind != yaml.MappingNode {
						return nil, fmt.Errorf("YAML merge key element must be a mapping")
					}
					for j := 0; j+1 < len(src.Content); j += 2 {
						mk, mv := src.Content[j], src.Content[j+1]
						if mk.Kind == yaml.ScalarNode && (explicit[mk.Value] || added[mk.Value]) {
							continue
						}
						if mk.Kind == yaml.ScalarNode {
							added[mk.Value] = true
						}
						out = append(out, mk, mv)
					}
				}
				continue
			}
			ek, err := expandYAMLNode(k, stack, budget, depth+1)
			if err != nil {
				return nil, err
			}
			ev, err := expandYAMLNode(v, stack, budget, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, ek, ev)
		}
		copied.Content = out
		return &copied, nil
	}
	if len(node.Content) > 0 {
		copied.Content = make([]*yaml.Node, len(node.Content))
		for i, child := range node.Content {
			ec, err := expandYAMLNode(child, stack, budget, depth+1)
			if err != nil {
				return nil, err
			}
			copied.Content[i] = ec
		}
	}
	return &copied, nil
}
