package media

import (
	"fmt"
	"strings"
)

// ImportKeys deduplicates and appends imported keys one time (no live link back to source patch).
func (s *Store) ImportKeys(items []KeyConfig) (added int, skipped int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	existing := map[string]bool{}
	for _, k := range cfg.Keys {
		existing[k.Provider+":"+strings.TrimSpace(k.APIKey)] = true
	}
	for _, it := range items {
		it.APIKey = strings.TrimSpace(it.APIKey)
		it.Provider = normalizeProvider(it.Provider)
		if it.APIKey == "" {
			skipped++
			continue
		}
		sig := it.Provider + ":" + it.APIKey
		if existing[sig] {
			skipped++
			continue
		}
		it.ID = newKeyID()
		it.Enabled = true
		if it.TierHint == "" {
			it.TierHint = "auto"
		}
		if it.ImportedFrom == "" {
			it.ImportedFrom = "gemini_key"
		}
		if it.Label == "" {
			it.Label = fmt.Sprintf("Imported %s Key %d", strings.Title(it.Provider), len(cfg.Keys)+1)
		}
		cfg.Keys = append(cfg.Keys, it)
		existing[sig] = true
		added++
	}
	if added > 0 {
		if err = s.saveConfigLocked(cfg); err != nil {
			return 0, skipped, err
		}
	}
	return added, skipped, nil
}

// MergeDiscoveredModels adds newly discovered models (with live metadata) into their sections without removing user toggles.
func (s *Store) MergeDiscoveredModels(provider string, modelIDs []string) (int, Config, error) {
	metas := make([]DiscoveredModelMeta, 0, len(modelIDs))
	for _, id := range modelIDs {
		metas = append(metas, DiscoveredModelMeta{ID: id})
	}
	return s.MergeDiscoveredModelMetas(provider, metas)
}

// MergeDiscoveredModelMetas merges live discovered models including DisplayName/Description notes.
func (s *Store) MergeDiscoveredModelMetas(provider string, items []DiscoveredModelMeta) (int, Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	prov := normalizeProvider(provider)
	added := 0
	updated := false
	for _, item := range items {
		id := strings.TrimPrefix(strings.TrimSpace(item.ID), "models/")
		secID := ClassifyDiscoveredModel(id)
		if secID == "" {
			continue
		}
		sec := cfg.Sections[secID]
		foundIdx := -1
		for i, m := range sec.Models {
			if strings.EqualFold(m.ID, id) {
				foundIdx = i
				break
			}
		}
		note := strings.TrimSpace(item.Description)
		if len(note) > 120 {
			note = note[:120]
		}
		lbl := strings.TrimSpace(item.DisplayName)
		if lbl == "" {
			lbl = id
		}
		if foundIdx < 0 {
			sec.Models = append(sec.Models, ModelEntry{
				ID:       id,
				Label:    lbl,
				Provider: prov,
				Enabled:  true,
				Legacy:   strings.Contains(strings.ToLower(id), "preview") || strings.Contains(strings.ToLower(id), "2.5"),
				Notes:    note,
			})
			cfg.Sections[secID] = sec
			added++
		} else if sec.Models[foundIdx].Label == sec.Models[foundIdx].ID && lbl != id {
			sec.Models[foundIdx].Label = lbl
			cfg.Sections[secID] = sec
			updated = true
		}
	}
	if added > 0 || updated {
		if err := s.saveConfigLocked(cfg); err != nil {
			return 0, Config{}, err
		}
	}
	return added, cfg, nil
}

// ResolveEnabledModel validates section & model toggles (fail-closed) and returns the selected ModelEntry.
func (s *Store) ResolveEnabledModel(section, requestedModel string) (SectionConfig, ModelEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.loadConfigLocked()
	sec, ok := cfg.Sections[section]
	if !ok {
		return SectionConfig{}, ModelEntry{}, fmt.Errorf("unknown media section: %s", section)
	}
	if !sec.Enabled {
		return sec, ModelEntry{}, fmt.Errorf("section_disabled: %s is disabled in Media & Voice settings", section)
	}
	target := strings.TrimPrefix(strings.TrimSpace(requestedModel), "models/")
	if target == "" {
		target = strings.TrimSpace(sec.DefaultModel)
	}
	for _, m := range sec.Models {
		if strings.EqualFold(m.ID, target) {
			if !m.Enabled {
				return sec, ModelEntry{}, fmt.Errorf("model_disabled: %s is disabled in Media & Voice settings", m.ID)
			}
			return sec, m, nil
		}
	}
	// Fail-closed: only configured enabled models are callable.
	return sec, ModelEntry{}, fmt.Errorf("model_disabled: %s is not enabled in %s section", target, section)
}
