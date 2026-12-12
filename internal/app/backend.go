package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"github.com/ZhenForest/xsbot-core/internal/admin"
	"github.com/ZhenForest/xsbot-core/internal/config"
	"github.com/ZhenForest/xsbot-core/internal/plugins"
)

type coreDraft struct {
	Schema int    `yaml:"schema_version"`
	Base   string `yaml:"base_revision"`
	Text   string `yaml:"text"`
}

func configDigest(c config.Config) string {
	b, _ := config.Encode(c)
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum[:])
}
func (a *App) coreBase() string { return configDigest(a.formal) }

// Read the stored candidate before redaction. Its revision includes the actual
// token, so a credential-only edit also invalidates stale browser tabs.
func (a *App) readCoreDraft() (coreDraft, config.Config, error) {
	var d coreDraft
	var c config.Config
	data, err := os.ReadFile(filepath.Join(a.Root, "data/config_draft.yaml"))
	if err != nil {
		return d, c, err
	}
	if config.DecodeStrict(data, &d) != nil || d.Schema != 1 ||
		config.DecodeStrict([]byte(d.Text), &c) != nil || c.Validate() != nil {
		return d, c, fmt.Errorf("existing Core draft damaged; explicit repair required")
	}
	return d, c, nil
}

func (a *App) backend() admin.Backend {
	return admin.Backend{
		DocumentEditors: a.manager.DocumentEditors,
		ReadDocument:    a.manager.ReadDocument,
		SaveDocument:    a.manager.SaveDocument,
		PluginConfiguration: func(ctx context.Context, id string) (any, error) {
			if id == "" {
				return a.manager.ConfigurationPlugins(), nil
			}
			return a.manager.Configuration(ctx, id)
		},
		SavePluginConfiguration:   a.manager.SaveConfiguration,
		PluginConfigurationAction: a.manager.ConfigurationAction,
		Initializing:              func() bool { return a.initializing.Load() || a.closing.Load() }, Logger: a.log, Restart: func() { a.Stop(true) },
		State: func() any {
			a.mu.Lock()
			defer a.mu.Unlock()
			revision, _, problems := a.rules.Snapshot()
			states := map[string]string{}
			for _, p := range a.manager.Instances {
				states[p.Descriptor.ID] = p.State()
			}
			running, formal := a.cfg, a.formal
			running.Connection.Token = ""
			formal.Connection.Token = ""
			return map[string]any{"connection": a.shared.Client.State(), "initializing": a.initializing.Load(), "closing": a.closing.Load(), "plugins": a.formal.Plugins, "installed": a.installed, "plugin_states": states, "rule_revision": revision, "rule_problems": problems, "restart_required": a.coreBase() != configDigest(a.cfg), "running_config": running, "formal_config": formal}
		},
		CoreDraft: func() (any, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			d, c, e := a.readCoreDraft()
			current := a.coreBase()
			if os.IsNotExist(e) {
				c, d.Base = a.formal, current
			} else if e != nil {
				return nil, e
			}
			revision := configDigest(c)
			if revision == current {
				d.Base = current
			}
			c.Connection.Token = ""
			formal := a.formal
			formal.Connection.Token = ""
			return map[string]any{"config": c, "formal": formal, "base": d.Base, "current_base": current, "draft_revision": revision, "draft_differs": revision != current}, nil
		},
		RebaseCore: func(from, current, revision string) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			d, c, e := a.readCoreDraft()
			if e != nil {
				return e
			}
			if current != a.coreBase() || d.Base != from || configDigest(c) != revision {
				return admin.ErrCoreDraftConflict
			}
			d.Base = current
			encoded, e := config.Encode(d)
			if e != nil {
				return e
			}
			return config.WriteAtomic(filepath.Join(a.Root, "data/config_draft.yaml"), encoded)
		},
		SaveCore: func(data []byte) (string, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			var request struct {
				Base     string        `json:"base"`
				Revision string        `json:"draft_revision"`
				Config   config.Config `json:"config"`
			}
			if e := config.DecodeWebJSON(data, &request); e != nil {
				return "", e
			}
			current := a.coreBase()
			if request.Base != current {
				return "", admin.ErrCoreDraftConflict
			}
			prior, previous, e := a.readCoreDraft()
			if os.IsNotExist(e) {
				previous = a.formal
			} else if e != nil {
				return "", e
			}
			revision := configDigest(previous)
			if request.Revision != revision || (prior.Base != current && revision != current) {
				return "", admin.ErrCoreDraftConflict
			}
			if request.Config.Connection.Token == "" {
				request.Config.Connection.Token = previous.Connection.Token
			}
			if e := request.Config.Validate(); e != nil {
				return "", e
			}
			present := map[string]bool{}
			for _, p := range request.Config.Plugins {
				present[p.ID] = true
			}
			for _, p := range a.formal.Plugins {
				if a.installed[p.ID] && !present[p.ID] {
					return "", fmt.Errorf("only missing plugin entries may be removed")
				}
			}
			text, e := config.Encode(request.Config)
			if e != nil {
				return "", e
			}
			d := coreDraft{Schema: 1, Base: request.Base, Text: string(text)}
			encoded, e := config.Encode(d)
			if e != nil {
				return "", e
			}
			if e = config.WriteAtomic(filepath.Join(a.Root, "data/config_draft.yaml"), encoded); e != nil {
				return "", e
			}
			return configDigest(request.Config), nil
		},
		ApplyCore: func(revision string) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.closing.Load() {
				return fmt.Errorf("closing")
			}
			d, c, e := a.readCoreDraft()
			if e != nil {
				return e
			}
			if d.Base != a.coreBase() || configDigest(c) != revision {
				return admin.ErrCoreDraftConflict
			}
			seen := map[int64]bool{}
			for _, plugin := range c.Plugins {
				if seen[plugin.Priority] {
					return fmt.Errorf("duplicate formal priority")
				}
				seen[plugin.Priority] = true
			}
			if a.closing.Load() {
				return fmt.Errorf("closing; candidate not committed")
			}
			if e = a.writeConfig(filepath.Join(a.Root, "config.yaml"), []byte(d.Text)); e != nil {
				// Rename can succeed before directory sync fails. Track the actual
				// formal file while still reporting the uncertain durability result.
				if disk, readErr := config.Read(filepath.Join(a.Root, "config.yaml")); readErr == nil && configDigest(disk) == configDigest(c) {
					a.formal = disk
				}
				return e
			}
			a.formal = c
			return nil
		},
		RuleDraft: a.rules.Draft, SaveRule: a.rules.SaveDraft,
		RuleRevision: a.rules.Revision,
		RuleCurrent: func(id string) (any, error) {
			if !plugins.ValidID(id) {
				return nil, fmt.Errorf("invalid plugin ID")
			}
			rev, text, e := a.rules.Current(id)
			problem := ""
			if e != nil {
				problem = e.Error()
			}
			return map[string]any{"revision": rev, "text": text, "problem": problem}, nil
		},
		PreviewRules: a.rules.Preview,
		ApplyRules: func(base, review string) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.closing.Load() {
				return fmt.Errorf("closing")
			}
			return a.rules.CommitReviewed(base, review, func(files map[string]config.RuleFile, persist func() error) error {
				if a.closing.Load() {
					return fmt.Errorf("closing")
				}
				return a.router.Commit(a.entries(files), func() error {
					if a.closing.Load() {
						return fmt.Errorf("closing; candidate not committed")
					}
					return persist()
				})
			})
		},
		RebaseRule: a.rules.Rebase,
		RuleForm: func(id string) (any, error) {
			d, e := a.rules.Draft(id)
			if e != nil {
				return nil, e
			}
			return config.ParseRules([]byte(d.Text), id)
		},
		EncodeRule: func(data []byte) (string, error) {
			var f config.RuleFile
			if e := config.DecodeWebJSON(data, &f); e != nil {
				return "", e
			}
			b, e := config.Encode(f)
			if e != nil {
				return "", e
			}
			return string(b), nil
		},
	}
}
