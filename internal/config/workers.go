package config

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Worker is a long-running background process (queue consumer, scheduler,
// WebSocket server, asset watcher...) started alongside a project's apps using
// one of the app's runtime images, mounts, and environment variables.
//
//	workers:
//	  queue: php artisan queue:work --tries=3
//	  scheduler:
//	    command: php artisan schedule:work
//	    app: web
//	    autostart: true
//	    description: Laravel task scheduler
type Worker struct {
	// Name is the key under `workers:`. Not serialized as a field.
	Name string `yaml:"-"`

	Command     string  `yaml:"command"`
	App         string  `yaml:"app,omitempty"`       // default: the project's primary app
	Autostart   *bool   `yaml:"autostart,omitempty"` // nil defaults to true
	Description string  `yaml:"description,omitempty"`
	Memory      string  `yaml:"memory,omitempty"` // optional memory cap (e.g. "512m")
	CPUs        float64 `yaml:"cpus,omitempty"`   // optional CPU cap (e.g. 1.0)
}

// Enabled reports whether this worker should run when the project starts.
func (w Worker) Enabled() bool {
	return w.Autostart == nil || *w.Autostart
}

var workerFields = map[string]bool{
	"command":     true,
	"app":         true,
	"autostart":   true,
	"description": true,
	"memory":      true,
	"cpus":        true,
}

var workerNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)

// Workers is an ordered set of background workers (YAML mapping preserving order).
type Workers []Worker

// UnmarshalYAML accepts `name: command` or `name: {command, app, autostart, description}`.
func (w *Workers) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: workers must be a mapping of worker name to definition", node.Line)
	}
	seen := map[string]bool{}
	out := make(Workers, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if seen[key.Value] {
			return fmt.Errorf("line %d: duplicate worker %q", key.Line, key.Value)
		}
		seen[key.Value] = true
		wk := Worker{Name: key.Value}
		switch value.Kind {
		case yaml.ScalarNode:
			wk.Command = value.Value
		case yaml.MappingNode:
			for j := 0; j+1 < len(value.Content); j += 2 {
				if f := value.Content[j]; !workerFields[f.Value] {
					return fmt.Errorf("line %d: workers.%s: unknown field %q", f.Line, key.Value, f.Value)
				}
			}
			if err := value.Decode(&wk); err != nil {
				return fmt.Errorf("workers.%s: %w", key.Value, err)
			}
			wk.Name = key.Value
		default:
			return fmt.Errorf("line %d: workers.%s: expected a command or a mapping", value.Line, key.Value)
		}
		out = append(out, wk)
	}
	*w = out
	return nil
}

// MarshalYAML writes a worker as a compact string when only command is set.
func (w Workers) MarshalYAML() (any, error) {
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, wk := range w {
		var value yaml.Node
		if wk.App == "" && wk.Description == "" && wk.Memory == "" && wk.CPUs == 0 && (wk.Autostart == nil || *wk.Autostart) {
			value = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: wk.Command}
		} else if err := value.Encode(wk); err != nil {
			return nil, fmt.Errorf("workers.%s: %w", wk.Name, err)
		}
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: wk.Name},
			&value,
		)
	}
	return node, nil
}

func validateWorkers(cfg *Config, fail func(string, ...any)) {
	apps := map[string]*App{}
	for i := range cfg.Apps {
		apps[cfg.Apps[i].Name] = &cfg.Apps[i]
	}
	for _, wk := range cfg.Workers {
		path := "workers." + wk.Name
		if !workerNamePattern.MatchString(wk.Name) {
			fail("%s: worker names must be lowercase letters, digits or '-', start with a letter (max 30 chars)", path)
		}
		if strings.TrimSpace(wk.Command) == "" {
			fail("%s.command: required", path)
		}
		target := cfg.PrimaryApp()
		if wk.App != "" {
			var ok bool
			target, ok = apps[wk.App]
			if !ok {
				fail("%s.app: no app named %q", path, wk.App)
				continue
			}
		}
		if target != nil && (target.Runtime == RuntimeStatic || target.Runtime == RuntimeProxy || target.Runtime == RuntimeCompose) {
			fail("%s: workers are not supported for %s apps (only php, node, python, ruby, go, image, dockerfile)", path, target.Runtime)
		}
		if wk.Memory != "" {
			if _, err := ParseMemoryLimit(wk.Memory); err != nil {
				fail("%s.memory: %v", path, err)
			}
		}
		if wk.CPUs < 0 || wk.CPUs > 64 {
			fail("%s.cpus: must be between 0 and 64", path)
		}
	}
}

