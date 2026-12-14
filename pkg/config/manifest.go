package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

type Manifest struct {
	CLI      CLIInfo                `yaml:"cli"`
	Auth     AuthInfo               `yaml:"auth"`
	Contexts map[string]ContextInfo `yaml:"contexts,omitempty"`
	Update   UpdateInfo             `yaml:"update,omitempty"`
	Skill    SkillInfo              `yaml:"skill,omitempty"`
	Workflow WorkflowInfo           `yaml:"workflow,omitempty"`
}

type ContextInfo struct {
	Env      string `yaml:"env,omitempty"`
	LocalSet bool   `yaml:"local_set,omitempty"`
}

type CLIInfo struct {
	Name          string `yaml:"name"`
	Short         string `yaml:"short"`
	ConfigDir     string `yaml:"config_dir"`
	ConfigDirEnv  string `yaml:"config_dir_env"`
	HostEnv       string `yaml:"host_env"`
	CommandPath   string `yaml:"command_path"`
	DefaultOutput string `yaml:"default_output,omitempty"`
}

func (c CLIInfo) OutputEnv() string {
	if c.Name == "" {
		return ""
	}
	return environmentPrefix(c.Name) + "_OUTPUT"
}

func environmentPrefix(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			return r
		}
		return '_'
	}, strings.ToUpper(name))
}

type UpdateInfo struct {
	GitHub *GitHubUpdate `yaml:"github,omitempty"`
}

type SkillInfo struct {
	Bundle  bool             `yaml:"bundle,omitempty"`
	Root    *string          `yaml:"root,omitempty"`
	Include SkillIncludeInfo `yaml:"include,omitempty"`
}

type SkillIncludeInfo struct {
	Path  string            `yaml:"path,omitempty"`
	Files map[string]string `yaml:"files,omitempty"`
}

func (s *SkillIncludeInfo) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		s.Path = node.Value
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("skill.include must be a string or mapping")
	}
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if seen[key.Value] {
			return fmt.Errorf("duplicate skill.include field %q", key.Value)
		}
		seen[key.Value] = true
		switch key.Value {
		case "path":
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
				return fmt.Errorf("skill.include.path must be a string")
			}
			s.Path = value.Value
		case "files":
			if value.Kind != yaml.MappingNode {
				return fmt.Errorf("skill.include.files must be a mapping")
			}
			s.Files = map[string]string{}
			for j := 0; j < len(value.Content); j += 2 {
				name, action := value.Content[j], value.Content[j+1]
				if name.Kind != yaml.ScalarNode || action.Kind != yaml.ScalarNode || name.Tag != "!!str" || action.Tag != "!!str" {
					return fmt.Errorf("skill.include.files entries must map file paths to actions")
				}
				if _, ok := s.Files[name.Value]; ok {
					return fmt.Errorf("duplicate skill.include.files entry %q", name.Value)
				}
				s.Files[name.Value] = action.Value
			}
		default:
			return fmt.Errorf("unknown skill.include field %q", key.Value)
		}
	}
	return nil
}

type GitHubUpdate struct {
	Owner string `yaml:"owner"`
	Repo  string `yaml:"repo"`
	Asset string `yaml:"asset"`
}

const (
	CommandPathAuto       = "auto"
	CommandPathFlat       = "flat"
	CommandPathNamespaced = "namespaced"
)

func Load(data []byte) (*Manifest, error) {
	var m Manifest
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse cli.yaml: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse cli.yaml: expected one YAML document")
	}
	m.CLI.Name = strings.TrimSpace(m.CLI.Name)
	if m.CLI.Name == "" {
		return nil, fmt.Errorf("cli.name is required")
	}
	if !cliNamePattern.MatchString(m.CLI.Name) {
		return nil, fmt.Errorf("cli.name must start with a letter and contain only letters, digits, dots, hyphens, or underscores")
	}
	if err := normalizeContexts(m.Contexts); err != nil {
		return nil, err
	}
	if err := normalizeWorkflow(&m.Workflow); err != nil {
		return nil, err
	}
	if m.Update.GitHub != nil {
		m.Update.GitHub.Owner = strings.TrimSpace(m.Update.GitHub.Owner)
		m.Update.GitHub.Repo = strings.TrimSpace(m.Update.GitHub.Repo)
		m.Update.GitHub.Asset = strings.TrimSpace(m.Update.GitHub.Asset)
		if m.Update.GitHub.Owner == "" || m.Update.GitHub.Repo == "" || m.Update.GitHub.Asset == "" {
			return nil, fmt.Errorf("update.github.owner, update.github.repo, and update.github.asset are required")
		}
	}
	if err := normalizeAuth(&m.Auth, m.Contexts); err != nil {
		return nil, err
	}
	m.CLI.CommandPath = strings.ToLower(strings.TrimSpace(m.CLI.CommandPath))
	if m.CLI.CommandPath == "" {
		m.CLI.CommandPath = CommandPathAuto
	}
	switch m.CLI.CommandPath {
	case CommandPathAuto, CommandPathFlat, CommandPathNamespaced:
	default:
		return nil, fmt.Errorf("cli.command_path must be one of %q, %q, or %q", CommandPathAuto, CommandPathFlat, CommandPathNamespaced)
	}
	m.CLI.DefaultOutput = strings.ToLower(strings.TrimSpace(m.CLI.DefaultOutput))
	if m.CLI.DefaultOutput == "yml" {
		m.CLI.DefaultOutput = "yaml"
	}
	switch m.CLI.DefaultOutput {
	case "", "table", "json", "yaml", "raw":
	default:
		return nil, fmt.Errorf("cli.default_output must be table, json, yaml, yml, or raw")
	}
	upper := environmentPrefix(m.CLI.Name)
	m.CLI.ConfigDir = strings.TrimSpace(m.CLI.ConfigDir)
	m.CLI.HostEnv = strings.TrimSpace(m.CLI.HostEnv)
	m.CLI.ConfigDirEnv = strings.TrimSpace(m.CLI.ConfigDirEnv)
	if m.CLI.ConfigDir == "" {
		m.CLI.ConfigDir = m.CLI.Name
	}
	if m.CLI.ConfigDirEnv == "" {
		m.CLI.ConfigDirEnv = upper + "_CONFIG_DIR"
	}
	if m.CLI.HostEnv == "" {
		m.CLI.HostEnv = upper + "_HOST"
	}
	if err := validateConfigDir(m.CLI.ConfigDir); err != nil {
		return nil, err
	}
	if !envNamePattern.MatchString(m.CLI.HostEnv) || !envNamePattern.MatchString(m.CLI.ConfigDirEnv) {
		return nil, fmt.Errorf("cli.host_env and cli.config_dir_env must be valid environment variable names")
	}
	if strings.EqualFold(m.CLI.HostEnv, m.CLI.ConfigDirEnv) {
		return nil, fmt.Errorf("cli.host_env and cli.config_dir_env must use different environment variable names")
	}
	outputEnv := m.CLI.OutputEnv()
	if strings.EqualFold(m.CLI.HostEnv, outputEnv) || strings.EqualFold(m.CLI.ConfigDirEnv, outputEnv) {
		return nil, fmt.Errorf("cli.host_env and cli.config_dir_env must not use the reserved output environment variable")
	}
	if m.Auth.Login != nil && strings.EqualFold(m.Auth.Login.ClientIDEnv, outputEnv) {
		return nil, fmt.Errorf("auth.login.client_id_env must not use the reserved output environment variable")
	}
	for name, info := range m.Contexts {
		if info.Env != "" && (strings.EqualFold(info.Env, m.CLI.HostEnv) || strings.EqualFold(info.Env, m.CLI.ConfigDirEnv) || strings.EqualFold(info.Env, outputEnv)) {
			return nil, fmt.Errorf("contexts.%s.env %q is reserved by CLI configuration", name, info.Env)
		}
	}
	return &m, nil
}

func normalizeContexts(contexts map[string]ContextInfo) error {
	seenEnv := map[string]string{}
	for name, info := range contexts {
		if !contextNamePattern.MatchString(name) {
			return fmt.Errorf("context name %q must contain only letters, digits, hyphens, or underscores and start with a letter", name)
		}
		info.Env = strings.TrimSpace(info.Env)
		if info.Env != "" {
			if !envNamePattern.MatchString(info.Env) {
				return fmt.Errorf("contexts.%s.env %q is not a valid environment variable name", name, info.Env)
			}
			envKey := strings.ToUpper(info.Env)
			if prior := seenEnv[envKey]; prior != "" {
				return fmt.Errorf("contexts %q and %q use the same environment variable %s", prior, name, info.Env)
			}
			seenEnv[envKey] = name
		}
		contexts[name] = info
	}
	return nil
}

func validateConfigDir(name string) error {
	if !filepath.IsLocal(name) || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("cli.config_dir must be a local directory name without path separators")
	}
	return nil
}

var cliNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]*$`)
var contextNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var (
	boundMu sync.RWMutex
	bound   *Manifest
)

func Bind(m *Manifest) {
	boundMu.Lock()
	bound = m
	boundMu.Unlock()
}

func Active() *Manifest {
	boundMu.RLock()
	defer boundMu.RUnlock()
	if bound == nil {
		panic("config: Active() called before Bind()")
	}
	return bound
}
