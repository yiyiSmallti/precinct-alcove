package shell

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/termsess"
)

type cliModel struct {
	id, label string
	efforts   []string
	variants  map[string]string
}

func agyModels(out string) []cliModel {
	var models []cliModel
	for line := range strings.Lines(out) {
		id, label, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || id == "" {
			continue
		}
		label = strings.TrimSpace(label)
		i := strings.LastIndex(id, "-")
		if i > 0 && slices.Contains(termsess.StartupControls(termsess.Agy).Efforts, id[i+1:]) {
			level := id[i+1:]
			suffix := " (" + level + ")"
			if strings.HasSuffix(strings.ToLower(label), suffix) {
				name := label[:len(label)-len(suffix)]
				j := slices.IndexFunc(models, func(m cliModel) bool { return m.label == name && m.variants != nil })
				if j < 0 {
					j = len(models)
					models = append(models, cliModel{id: id, label: name, variants: map[string]string{}})
				}
				m := &models[j]
				if m.variants[level] == "" {
					m.efforts = append(m.efforts, level)
				}
				m.variants[level] = id
				continue
			}
		}
		models = append(models, cliModel{id: id, label: label})
	}
	return models
}

func claudeModels(out string) []cliModel {
	for line := range strings.Lines(out) {
		var msg struct {
			Response struct {
				RequestID string `json:"request_id"`
				Response  struct {
					Models []struct {
						Value, DisplayName, ResolvedModel string
						SupportedEffortLevels             []string
					}
				}
			}
		}
		if json.Unmarshal([]byte(line), &msg) != nil || msg.Response.RequestID != "models" {
			continue
		}
		var models []cliModel
		for _, m := range msg.Response.Response.Models {
			if m.Value == "" || m.Value == "default" {
				continue
			}
			label := m.ResolvedModel
			if label == "" {
				label = m.DisplayName
			}
			if label == "" || strings.Contains(m.Value, "[") {
				label = m.Value
			}
			var levels []string
			for _, e := range m.SupportedEffortLevels {
				if slices.Contains(termsess.StartupControls(termsess.Claude).Efforts, e) {
					levels = append(levels, e)
				}
			}
			models = append(models, cliModel{id: m.Value, label: label, efforts: levels})
		}
		return models
	}
	return nil
}

func (s *Shell) readCLIModels(ctx context.Context, program string) []cliModel {
	if program == termsess.Codex {
		var cache struct {
			Models []struct {
				Slug, Visibility string
				Supported        []struct{ Effort string } `json:"supported_reasoning_levels"`
			}
		}
		data, err := os.ReadFile(filepath.Join(termsess.CodexHome(), "models_cache.json"))
		if err != nil || json.Unmarshal(data, &cache) != nil {
			return nil
		}
		var models []cliModel
		for _, m := range cache.Models {
			if m.Visibility != "list" || m.Slug == "" {
				continue
			}
			model := cliModel{id: m.Slug, label: m.Slug}
			for _, l := range m.Supported {
				if slices.Contains(termsess.StartupControls(program).Efforts, l.Effort) {
					model.efforts = append(model.efforts, l.Effort)
				}
			}
			models = append(models, model)
		}
		return models
	}
	inv, err := s.App.AgentSettings().Resolve(ctx, program, false)
	path := inv.Command
	if err != nil || path == "" {
		return nil
	}
	if program == termsess.Claude {
		cmd := exec.CommandContext(ctx, path, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--no-session-persistence", "--strict-mcp-config")
		cmd.Env = append(os.Environ(), inv.Env...)
		cmd.Stdin = strings.NewReader("{\"type\":\"control_request\",\"request_id\":\"models\",\"request\":{\"subtype\":\"initialize\"}}\n")
		cmd.WaitDelay = time.Second
		out, _ := cmd.Output()
		return claudeModels(string(out))
	}
	if program == termsess.Agy {
		cmd := exec.CommandContext(ctx, path, "models")
		cmd.Env = append(os.Environ(), inv.Env...)
		out, err := cmd.Output()
		if err == nil {
			return agyModels(string(out))
		}
	}
	return nil
}

func (s *Shell) loadCLIModels(d *cliDraft, program string) {
	d.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		models := s.readCLIModels(ctx, program)
		s.post(func() {
			d.loading = false
			d.failed = len(models) == 0
			if !d.failed {
				d.models = models
			}
		})
	}()
}

func (d *cliDraft) selected() *cliModel {
	if d.custom {
		return nil
	}
	for i, m := range d.models {
		if m.id == d.Model {
			return &d.models[i]
		}
	}
	return nil
}
