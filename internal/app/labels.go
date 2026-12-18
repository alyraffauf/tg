package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/alyraffauf/tg/tangled"
)

// Label is a repository label definition, or a definition applied to an issue
// or pull request. An applied label whose definition no longer exists keeps
// its definition URI and has an empty Name.
type Label struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	URI   string `json:"uri"`
}

// LabelEditInput names labels to apply to, remove from, or replace on a
// ticket. Each entry matches a repository definition by exact name, key, or
// definition AT-URI.
type LabelEditInput struct {
	AddLabels    []string
	RemoveLabels []string
	ClearLabels  bool
}

func (input LabelEditInput) isEmpty() bool {
	return !input.ClearLabels && len(input.AddLabels) == 0 && len(input.RemoveLabels) == 0
}

var (
	// ErrIncompleteLabelCatalog prevents name resolution against partial definitions.
	ErrIncompleteLabelCatalog = errors.New("label definitions are incomplete")
	// ErrUnknownLabel means no repository label definition has the given name or key.
	ErrUnknownLabel = errors.New("unknown label")
	// ErrAmbiguousLabel means several repository label definitions match the
	// given name or key, so an operation cannot tell which one to select.
	ErrAmbiguousLabel = errors.New("ambiguous label")
	// ErrConflictingLabelEdit means one edit both adds and removes a label.
	ErrConflictingLabelEdit = errors.New("label is both added and removed")
	// ErrConflictingLabelClear means one edit both clears all labels and removes
	// specific labels.
	ErrConflictingLabelClear = errors.New("cannot clear all labels and remove specific labels in the same edit")
)

// labelCatalog indexes one repository's label definitions by record key, URI,
// and name. Definition names are not unique upstream.
type labelCatalog struct {
	repoDID     string
	definitions []tangled.LabelDefinition
	byKey       map[string]tangled.LabelDefinition
	byURI       map[string]tangled.LabelDefinition
	keysByName  map[string][]string
	// available is false when the definitions could not be read; applied
	// labels then render as URIs without per-label warnings.
	available bool
}

func newLabelCatalog(repoDID string, definitions []tangled.LabelDefinition) labelCatalog {
	catalog := labelCatalog{
		repoDID:     repoDID,
		definitions: definitions,
		byKey:       make(map[string]tangled.LabelDefinition, len(definitions)),
		byURI:       make(map[string]tangled.LabelDefinition, len(definitions)),
		keysByName:  make(map[string][]string, len(definitions)),
		available:   true,
	}
	for _, definition := range definitions {
		catalog.byKey[definition.Key] = definition
		if definition.URI != "" {
			catalog.byURI[definition.URI] = definition
		}
		catalog.keysByName[definition.Name] = append(catalog.keysByName[definition.Name], definition.Key)
	}
	return catalog
}

func unavailableLabelCatalog(repoDID string) labelCatalog {
	catalog := newLabelCatalog(repoDID, nil)
	catalog.available = false
	return catalog
}

// loadLabelCatalog reads every label definition of a repository.
func (s *Service) loadLabelCatalog(ctx context.Context, repoDID string) (labelCatalog, []RecordWarning, error) {
	list, err := s.appview.ListLabelDefinitions(ctx, repoDID)
	if err != nil {
		return labelCatalog{}, nil, err
	}
	return newLabelCatalog(repoDID, list.Items), recordWarnings(list.Warnings), nil
}

func (s *Service) loadCompleteLabelCatalog(ctx context.Context, repoDID string) (labelCatalog, error) {
	catalog, warnings, err := s.loadLabelCatalog(ctx, repoDID)
	if err != nil {
		return labelCatalog{}, err
	}
	if len(warnings) > 0 {
		return labelCatalog{}, fmt.Errorf("%w: %s", ErrIncompleteLabelCatalog, warnings[0].Error)
	}
	return catalog, nil
}

// loadDisplayLabelCatalog reads label definitions for rendering. Reads that
// only display labels still succeed when definitions are unavailable.
func (s *Service) loadDisplayLabelCatalog(ctx context.Context, repoDID string) (labelCatalog, []RecordWarning) {
	catalog, warnings, err := s.loadLabelCatalog(ctx, repoDID)
	if err != nil {
		return unavailableLabelCatalog(repoDID), []RecordWarning{{Error: fmt.Sprintf("label names unavailable: %v", err)}}
	}
	return catalog, warnings
}

func (c labelCatalog) definitionLabels() []Label {
	labels := make([]Label, 0, len(c.definitions))
	for _, definition := range c.definitions {
		labels = append(labels, labelFromDefinition(definition))
	}
	return labels
}

func labelFromDefinition(definition tangled.LabelDefinition) Label {
	return Label{Name: definition.Name, Color: definition.Color, URI: definition.URI}
}

func (c labelCatalog) definitionURI(key string) string {
	return "at://" + c.repoDID + "/" + tangled.LabelDefinitionCollection + "/" + key
}

// appliedLabels renders a ticket's label tokens in their stored order, once
// per definition. It returns the keys that have no definition.
func (c labelCatalog) appliedLabels(tokens []tangled.LabelToken) ([]Label, []string) {
	labels := make([]Label, 0, len(tokens))
	var unresolvedKeys []string
	for _, key := range appliedLabelKeys(tokens) {
		definition, found := c.byKey[key]
		if !found {
			labels = append(labels, Label{URI: c.definitionURI(key)})
			if c.available {
				unresolvedKeys = append(unresolvedKeys, key)
			}
			continue
		}
		labels = append(labels, labelFromDefinition(definition))
	}
	return labels, unresolvedKeys
}

func appliedLabelKeys(tokens []tangled.LabelToken) []string {
	keys := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if (token.Type != "" && token.Type != tangled.LabelTokenType) || token.Key == "" || slices.Contains(keys, token.Key) {
			continue
		}
		keys = append(keys, token.Key)
	}
	return keys
}

func unresolvedLabelMessage(keys []string) string {
	return "applied label definitions not found: " + strings.Join(keys, ", ")
}

// resolveSearchLabels translates filter references (exact name, key, or
// definition AT-URI) to deduplicated label names for Bobbin's search endpoint.
// A shared exact name matches a ticket carrying any of its definitions; filters
// that Bobbin cannot express without matching another definition (such as
// case-colliding names or one key of a shared name) are rejected.
func (c labelCatalog) resolveSearchLabels(refs []string) ([]string, error) {
	resolved := make([]string, 0, len(refs))
	for _, ref := range refs {
		name, err := c.searchLabelName(ref)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(resolved, name) {
			resolved = append(resolved, name)
		}
	}
	return resolved, nil
}

func (c labelCatalog) searchLabelName(ref string) (string, error) {
	if def, found := c.byURI[ref]; found {
		return c.uniqueSearchName(ref, def)
	}
	nameKeys := c.keysByName[ref]
	keyDef, byKey := c.byKey[ref]
	if len(nameKeys) > 0 {
		if byKey && keyDef.Name != ref {
			return "", c.ambiguousLabelError(ref, append([]string{keyDef.Key}, nameKeys...))
		}
		for _, other := range c.definitions {
			if other.Name != ref && strings.EqualFold(other.Name, ref) {
				return "", fmt.Errorf("%w %q collides case-insensitively with %q; label search matches names case-insensitively", ErrAmbiguousLabel, ref, other.Name)
			}
		}
		return ref, nil
	}
	if byKey {
		return c.uniqueSearchName(ref, keyDef)
	}
	return "", fmt.Errorf("%w %q", ErrUnknownLabel, ref)
}

func (c labelCatalog) uniqueSearchName(ref string, def tangled.LabelDefinition) (string, error) {
	for _, other := range c.definitions {
		if other.Key != def.Key && strings.EqualFold(other.Name, def.Name) {
			return "", fmt.Errorf("%w %q shares name %q with another label; label search matches names case-insensitively", ErrAmbiguousLabel, ref, def.Name)
		}
	}
	return def.Name, nil
}

func (c labelCatalog) ambiguousLabelError(ref string, keys []string) error {
	uris := make([]string, 0, len(keys))
	for _, key := range keys {
		uris = append(uris, c.definitionURI(key))
	}
	return fmt.Errorf("%w %q matches %s", ErrAmbiguousLabel, ref, strings.Join(uris, ", "))
}

// editKey resolves a definition AT-URI, record key, or exact label name to the
// single definition an operation applies or removes.
func (c labelCatalog) editKey(ref string) (string, error) {
	if def, found := c.byURI[ref]; found {
		return def.Key, nil
	}
	var matched []string
	if def, found := c.byKey[ref]; found {
		matched = append(matched, def.Key)
	}
	for _, key := range c.keysByName[ref] {
		if !slices.Contains(matched, key) {
			matched = append(matched, key)
		}
	}
	switch len(matched) {
	case 0:
		return "", fmt.Errorf("%w %q", ErrUnknownLabel, ref)
	case 1:
		return matched[0], nil
	default:
		return "", c.ambiguousLabelError(ref, matched)
	}
}

// checkLabelEditConflicts rejects an edit that clears and removes labels
// together, or names one label on both add and remove sides.
func checkLabelEditConflicts(input LabelEditInput) error {
	if input.ClearLabels && len(input.RemoveLabels) > 0 {
		return ErrConflictingLabelClear
	}
	for _, name := range input.AddLabels {
		if slices.Contains(input.RemoveLabels, name) {
			return fmt.Errorf("%w: %q", ErrConflictingLabelEdit, name)
		}
	}
	return nil
}

type labelKeyEdit struct {
	add    []string
	remove []string
	clear  bool
}

func (c labelCatalog) resolveLabelEdit(input LabelEditInput) (labelKeyEdit, error) {
	if err := checkLabelEditConflicts(input); err != nil {
		return labelKeyEdit{}, err
	}
	edit := labelKeyEdit{clear: input.ClearLabels}
	for _, ref := range input.AddLabels {
		key, err := c.editKey(ref)
		if err != nil {
			return labelKeyEdit{}, err
		}
		edit.add = append(edit.add, key)
	}
	for _, ref := range input.RemoveLabels {
		key, err := c.editKey(ref)
		if err != nil {
			return labelKeyEdit{}, err
		}
		if slices.Contains(edit.add, key) {
			return labelKeyEdit{}, fmt.Errorf("%w: %q", ErrConflictingLabelEdit, ref)
		}
		edit.remove = append(edit.remove, key)
	}
	return edit, nil
}

// resolveCreateTicketLabels resolves and deduplicates initial labels for a
// newly created issue or pull request.
func (s *Service) resolveCreateTicketLabels(ctx context.Context, repoDID string, refs []string) ([]tangled.LabelToken, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	catalog, err := s.loadCompleteLabelCatalog(ctx, repoDID)
	if err != nil {
		return nil, fmt.Errorf("read label definitions: %w", err)
	}
	keys := make([]string, 0, len(refs))
	tokens := make([]tangled.LabelToken, 0, len(refs))
	for _, ref := range refs {
		key, err := catalog.editKey(ref)
		if err != nil {
			return nil, err
		}
		if slices.Contains(keys, key) {
			continue
		}
		keys = append(keys, key)
		tokens = append(tokens, tangled.LabelToken{Type: tangled.LabelTokenType, Key: key})
	}
	return tokens, nil
}

// applyLabelKeyEdit rewrites a ticket record's tangledLabels in place. It
// drops duplicate label tokens and omits the field when no labels remain.
// Non-token entries pass through unchanged on incremental edits so outbound
// validation rejects unknown union types; clearing refuses records with
// unsupported label entries rather than reporting a false no-op. It reports
// whether the stored value changed.
func applyLabelKeyEdit(record map[string]any, edit labelKeyEdit) (bool, error) {
	existing, _ := record["tangledLabels"].([]any)
	if edit.clear {
		return applyClearLabelKeyEdit(record, existing, edit.add)
	}
	updated := make([]any, 0, len(existing)+len(edit.add))
	var keptKeys []string
	changed := false
	for _, entry := range existing {
		key, isToken := labelTokenKey(entry)
		if !isToken {
			updated = append(updated, entry)
			continue
		}
		if slices.Contains(edit.remove, key) || slices.Contains(keptKeys, key) {
			changed = true
			continue
		}
		keptKeys = append(keptKeys, key)
		updated = append(updated, entry)
	}
	for _, key := range edit.add {
		if slices.Contains(keptKeys, key) {
			continue
		}
		keptKeys = append(keptKeys, key)
		changed = true
		updated = append(updated, map[string]any{"$type": tangled.LabelTokenType, "key": key})
	}

	setRecordLabels(record, updated)
	return changed, nil
}

func applyClearLabelKeyEdit(record map[string]any, existing []any, addKeys []string) (bool, error) {
	var beforeKeys []string
	for _, entry := range existing {
		key, isToken := labelTokenKey(entry)
		if !isToken {
			return false, errors.New("ticket contains unsupported label entry; cannot clear labels")
		}
		beforeKeys = append(beforeKeys, key)
	}
	afterKeys := make([]string, 0, len(addKeys))
	for _, key := range addKeys {
		if !slices.Contains(afterKeys, key) {
			afterKeys = append(afterKeys, key)
		}
	}
	updated := make([]any, 0, len(afterKeys))
	for _, key := range afterKeys {
		updated = append(updated, map[string]any{"$type": tangled.LabelTokenType, "key": key})
	}
	setRecordLabels(record, updated)
	return !slices.Equal(beforeKeys, afterKeys), nil
}

func setRecordLabels(record map[string]any, updated []any) {
	if len(updated) == 0 {
		delete(record, "tangledLabels")
		return
	}
	record["tangledLabels"] = updated
}

func labelTokenKey(entry any) (string, bool) {
	token, _ := entry.(map[string]any)
	if tokenType, present := token["$type"]; present && tokenType != tangled.LabelTokenType {
		return "", false
	}
	key, _ := token["key"].(string)
	return key, key != ""
}

// Knot serializes label tokens without a union discriminator. Restore the
// discriminator for the local outbound validator without accepting unknown types.
func normalizeTicketLabelTokens(record map[string]any) {
	entries, _ := record["tangledLabels"].([]any)
	for _, entry := range entries {
		if _, known := labelTokenKey(entry); known {
			if token, ok := entry.(map[string]any); ok {
				token["$type"] = tangled.LabelTokenType
			}
		}
	}
}

// recordLabelKeys returns the label keys stored in a raw ticket record.
func recordLabelKeys(record map[string]any) []string {
	entries, _ := record["tangledLabels"].([]any)
	var keys []string
	for _, entry := range entries {
		if key, isToken := labelTokenKey(entry); isToken && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}
