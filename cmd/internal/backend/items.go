package backend

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/bluesky-social/indigo/atproto/atclient"

	"github.com/alyraffauf/tg/tangled"
)

// DefaultListLimit is the page size used when listing issues, pulls, and
// records via the appview or PDS.
const DefaultListLimit int64 = 100

func StringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// ResolveAuthor uses the DID when an author has no usable handle.
func (s *Client) ResolveAuthor(ctx context.Context, did string) Author {
	return Author{DID: did, Handle: s.OwnerHandle(ctx, did)}
}

// BuildItems decodes listing records and reports records it could not use.
func (s *Client) BuildItems(ctx context.Context, items []tangled.ListItem, pull bool, catalog LabelCatalog) ([]Item, []RecordWarning) {
	result := make([]Item, 0, len(items))
	var warnings []RecordWarning

	for _, listItem := range items {
		item, itemWarnings, ok := s.buildItem(ctx, listItem, pull, catalog)
		warnings = append(warnings, itemWarnings...)
		if ok {
			result = append(result, item)
		}
	}

	return result, warnings
}

func (s *Client) buildItem(ctx context.Context, listItem tangled.ListItem, pull bool, catalog LabelCatalog) (Item, []RecordWarning, bool) {
	ticket, err := DecodeTicket(listItem.Value, pull)
	if err != nil {
		return Item{}, []RecordWarning{{URI: listItem.URI, Error: fmt.Sprintf("decode record: %v", err)}}, false
	}

	updated := listItem.StateUpdatedAt
	if updated == "" {
		updated = ticket.CreatedAt
	}

	var warnings []RecordWarning
	sourceBranch, head, roundCount, patchWarning := s.pullPatchSummary(ctx, listItem.URI, pull)
	if patchWarning != nil {
		warnings = append(warnings, *patchWarning)
	}

	labels, unresolvedKeys := catalog.AppliedLabels(ticket.TangledLabels)
	if len(unresolvedKeys) > 0 {
		warnings = append(warnings, RecordWarning{URI: listItem.URI, Error: UnresolvedLabelMessage(unresolvedKeys)})
	}

	title := ticket.Title.Text
	if title == "" {
		title = "(no title)"
	}

	return Item{
		Rkey:         ExtractRKey(listItem.URI),
		URI:          listItem.URI,
		Title:        title,
		State:        listItem.State,
		Author:       s.ResolveAuthor(ctx, listItem.Author),
		CreatedAt:    ticket.CreatedAt,
		UpdatedAt:    updated,
		CommentCount: listItem.CommentCount,
		SourceBranch: sourceBranch,
		Head:         head,
		RoundCount:   roundCount,
		TargetBranch: ticket.TargetBranch,
		Labels:       labels,
		Assignees:    s.ResolveAuthors(ctx, ticket.Assignees),
	}, warnings, true
}

func (s *Client) pullPatchSummary(ctx context.Context, uri string, pull bool) (sourceBranch, head string, roundCount int, warning *RecordWarning) {
	if !pull {
		return "", "", 0, nil
	}
	patches, err := s.Appview.ListPatches(ctx, uri)
	if err != nil {
		return "", "", 0, &RecordWarning{URI: uri, Error: fmt.Sprintf("read patch source: %v", err)}
	}
	roundCount = len(patches)
	if roundCount == 0 {
		return "", "", 0, nil
	}
	latest := patches[roundCount-1]
	head = latest.Value.Head.OID
	if latest.Value.Source != nil {
		sourceBranch = latest.Value.Source.Branch
	}
	return sourceBranch, head, roundCount, nil
}

func RecordWarnings(warnings []tangled.RecordWarning) []RecordWarning {
	result := make([]RecordWarning, 0, len(warnings))
	for _, warning := range warnings {
		result = append(result, RecordWarning{URI: warning.URI, Error: warning.Error})
	}
	return result
}

func ExtractDID(uri string) string {
	uri = strings.TrimPrefix(uri, "at://")
	did, _, _ := strings.Cut(uri, "/")
	return did
}

func ExtractRKey(uri string) string {
	if _, after, ok := strings.CutLast(uri, "/"); ok {
		return after
	}
	return uri
}

func (s *Client) ResolveAuthors(ctx context.Context, dids []string) []Author {
	authors := make([]Author, 0, len(dids))
	for _, did := range dids {
		if did == "" {
			continue
		}
		authors = append(authors, s.ResolveAuthor(ctx, did))
	}
	return authors
}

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

func (input LabelEditInput) IsEmpty() bool {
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

// LabelCatalog indexes one repository's label definitions by record key, URI,
// and name. Definition names are not unique upstream.
type LabelCatalog struct {
	repoDID     string
	definitions []tangled.LabelDefinition
	byKey       map[string]tangled.LabelDefinition
	byURI       map[string]tangled.LabelDefinition
	keysByName  map[string][]string
	// available is false when the definitions could not be read; applied
	// labels then render as URIs without per-label warnings.
	available bool
}

func NewLabelCatalog(repoDID string, definitions []tangled.LabelDefinition) LabelCatalog {
	catalog := LabelCatalog{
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

func unavailableLabelCatalog(repoDID string) LabelCatalog {
	catalog := NewLabelCatalog(repoDID, nil)
	catalog.available = false
	return catalog
}

// loadLabelCatalog reads every label definition of a repository.
func (s *Client) loadLabelCatalog(ctx context.Context, repoDID string) (LabelCatalog, []RecordWarning, error) {
	list, err := s.Appview.ListLabelDefinitions(ctx, repoDID)
	if err != nil {
		return LabelCatalog{}, nil, err
	}
	return NewLabelCatalog(repoDID, list.Items), RecordWarnings(list.Warnings), nil
}

func (s *Client) LoadCompleteLabelCatalog(ctx context.Context, repoDID string) (LabelCatalog, error) {
	catalog, warnings, err := s.loadLabelCatalog(ctx, repoDID)
	if err != nil {
		return LabelCatalog{}, err
	}
	if len(warnings) > 0 {
		return LabelCatalog{}, fmt.Errorf("%w: %s", ErrIncompleteLabelCatalog, warnings[0].Error)
	}
	return catalog, nil
}

// LoadDisplayLabelCatalog reads label definitions for rendering. Reads that
// only display labels still succeed when definitions are unavailable.
func (s *Client) LoadDisplayLabelCatalog(ctx context.Context, repoDID string) (LabelCatalog, []RecordWarning) {
	catalog, warnings, err := s.loadLabelCatalog(ctx, repoDID)
	if err != nil {
		return unavailableLabelCatalog(repoDID), []RecordWarning{{Error: fmt.Sprintf("label names unavailable: %v", err)}}
	}
	return catalog, warnings
}

func (c LabelCatalog) DefinitionLabels() []Label {
	labels := make([]Label, 0, len(c.definitions))
	for _, definition := range c.definitions {
		labels = append(labels, labelFromDefinition(definition))
	}
	return labels
}

func labelFromDefinition(definition tangled.LabelDefinition) Label {
	return Label{Name: definition.Name, Color: definition.Color, URI: definition.URI}
}

func (c LabelCatalog) definitionURI(key string) string {
	return "at://" + c.repoDID + "/" + tangled.LabelDefinitionCollection + "/" + key
}

// AppliedLabels renders a ticket's label tokens in their stored order, once
// per definition. It returns the keys that have no definition.
func (c LabelCatalog) AppliedLabels(tokens []tangled.LabelToken) ([]Label, []string) {
	labels := make([]Label, 0, len(tokens))
	var unresolvedKeys []string
	for _, key := range AppliedLabelKeys(tokens) {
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

func AppliedLabelKeys(tokens []tangled.LabelToken) []string {
	keys := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if (token.Type != "" && token.Type != tangled.LabelTokenType) || token.Key == "" || slices.Contains(keys, token.Key) {
			continue
		}
		keys = append(keys, token.Key)
	}
	return keys
}

func UnresolvedLabelMessage(keys []string) string {
	return "applied label definitions not found: " + strings.Join(keys, ", ")
}

// ResolveSearchLabels translates filter references (exact name, key, or
// definition AT-URI) to deduplicated label names for Bobbin's search endpoint.
// A shared exact name matches a ticket carrying any of its definitions; filters
// that Bobbin cannot express without matching another definition (such as
// case-colliding names or one key of a shared name) are rejected.
func (c LabelCatalog) ResolveSearchLabels(refs []string) ([]string, error) {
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

func (c LabelCatalog) searchLabelName(ref string) (string, error) {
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

func (c LabelCatalog) uniqueSearchName(ref string, def tangled.LabelDefinition) (string, error) {
	for _, other := range c.definitions {
		if other.Key != def.Key && strings.EqualFold(other.Name, def.Name) {
			return "", fmt.Errorf("%w %q shares name %q with another label; label search matches names case-insensitively", ErrAmbiguousLabel, ref, def.Name)
		}
	}
	return def.Name, nil
}

func (c LabelCatalog) ambiguousLabelError(ref string, keys []string) error {
	uris := make([]string, 0, len(keys))
	for _, key := range keys {
		uris = append(uris, c.definitionURI(key))
	}
	return fmt.Errorf("%w %q matches %s", ErrAmbiguousLabel, ref, strings.Join(uris, ", "))
}

// editKey resolves a definition AT-URI, record key, or exact label name to the
// single definition an operation applies or removes.
func (c LabelCatalog) editKey(ref string) (string, error) {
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

// CheckLabelEditConflicts rejects an edit that clears and removes labels
// together, or names one label on both add and remove sides.
func CheckLabelEditConflicts(input LabelEditInput) error {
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

type LabelKeyEdit struct {
	add    []string
	Remove []string
	Clear  bool
}

func (c LabelCatalog) ResolveLabelEdit(input LabelEditInput) (LabelKeyEdit, error) {
	if err := CheckLabelEditConflicts(input); err != nil {
		return LabelKeyEdit{}, err
	}
	edit := LabelKeyEdit{Clear: input.ClearLabels}
	for _, ref := range input.AddLabels {
		key, err := c.editKey(ref)
		if err != nil {
			return LabelKeyEdit{}, err
		}
		edit.add = append(edit.add, key)
	}
	for _, ref := range input.RemoveLabels {
		key, err := c.editKey(ref)
		if err != nil {
			return LabelKeyEdit{}, err
		}
		if slices.Contains(edit.add, key) {
			return LabelKeyEdit{}, fmt.Errorf("%w: %q", ErrConflictingLabelEdit, ref)
		}
		edit.Remove = append(edit.Remove, key)
	}
	return edit, nil
}

// ResolveCreateTicketLabels resolves and deduplicates initial labels for a
// newly created issue or pull request.
func (s *Client) ResolveCreateTicketLabels(ctx context.Context, repoDID string, refs []string) ([]tangled.LabelToken, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	catalog, err := s.LoadCompleteLabelCatalog(ctx, repoDID)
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

// ApplyLabelKeyEdit rewrites a ticket record's tangledLabels in place. It
// drops duplicate label tokens and omits the field when no labels remain.
// Non-token entries pass through unchanged on incremental edits so outbound
// validation rejects unknown union types; clearing refuses records with
// unsupported label entries rather than reporting a false no-op. It reports
// whether the stored value changed.
func ApplyLabelKeyEdit(record map[string]any, edit LabelKeyEdit) (bool, error) {
	existing, _ := record["tangledLabels"].([]any)
	if edit.Clear {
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
		if slices.Contains(edit.Remove, key) || slices.Contains(keptKeys, key) {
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

// NormalizeTicketLabelTokens restores the type of known label tokens.
// Knot serializes label tokens without a union discriminator. Restore the
// discriminator for the local outbound validator without accepting unknown types.
func NormalizeTicketLabelTokens(record map[string]any) {
	entries, _ := record["tangledLabels"].([]any)
	for _, entry := range entries {
		if _, known := labelTokenKey(entry); known {
			if token, ok := entry.(map[string]any); ok {
				token["$type"] = tangled.LabelTokenType
			}
		}
	}
}

// RecordLabelKeys returns the label keys stored in a raw ticket record.
func RecordLabelKeys(record map[string]any) []string {
	entries, _ := record["tangledLabels"].([]any)
	var keys []string
	for _, entry := range entries {
		if key, isToken := labelTokenKey(entry); isToken && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

func (c LabelCatalog) UnresolvedKeys(keys []string) []string {
	var unresolved []string
	for _, key := range keys {
		if _, found := c.byKey[key]; !found {
			unresolved = append(unresolved, key)
		}
	}
	return unresolved
}

func (c LabelCatalog) resolveDefinitionSelector(selector string) (string, bool, error) {
	if key, found, err := c.resolveExactSelector(selector); found || err != nil {
		return key, found, err
	}
	trimmed := strings.TrimSpace(selector)
	if trimmed != selector {
		if key, found, err := c.resolveExactSelector(trimmed); found || err != nil {
			return key, found, err
		}
	}
	var foldMatches []string
	for _, def := range c.definitions {
		if strings.EqualFold(def.Name, trimmed) {
			foldMatches = append(foldMatches, def.Key)
		}
	}
	switch len(foldMatches) {
	case 0:
		return "", false, nil
	case 1:
		return foldMatches[0], true, nil
	default:
		uris := make([]string, 0, len(foldMatches))
		for _, k := range foldMatches {
			uris = append(uris, c.definitionURI(k))
		}
		return "", false, fmt.Errorf("%w %q matches %s; pass the label key or AT-URI", ErrAmbiguousLabel, selector, strings.Join(uris, ", "))
	}
}

func (c LabelCatalog) resolveExactSelector(selector string) (string, bool, error) {
	keyDef, hasKey := c.byKey[selector]
	nameKeys := c.keysByName[selector]
	if hasKey {
		var conflicting []string
		for _, k := range nameKeys {
			if k != keyDef.Key {
				conflicting = append(conflicting, k)
			}
		}
		if len(conflicting) == 0 {
			return keyDef.Key, true, nil
		}
		uris := make([]string, 0, 1+len(conflicting))
		uris = append(uris, c.definitionURI(keyDef.Key))
		for _, k := range conflicting {
			uris = append(uris, c.definitionURI(k))
		}
		return "", false, fmt.Errorf("%w %q matches %s; pass the full AT-URI to select unambiguously", ErrAmbiguousLabel, selector, strings.Join(uris, ", "))
	}
	switch len(nameKeys) {
	case 0:
		return "", false, nil
	case 1:
		return nameKeys[0], true, nil
	default:
		uris := make([]string, 0, len(nameKeys))
		for _, k := range nameKeys {
			uris = append(uris, c.definitionURI(k))
		}
		return "", false, fmt.Errorf("%w %q matches %s; pass the label key or AT-URI", ErrAmbiguousLabel, selector, strings.Join(uris, ", "))
	}
}

func (c LabelCatalog) DefinitionForMutation(selector string) (tangled.LabelDefinition, error) {
	key, found, err := c.resolveDefinitionSelector(selector)
	if err != nil {
		return tangled.LabelDefinition{}, err
	}
	if !found {
		return tangled.LabelDefinition{}, fmt.Errorf("%w %q", ErrUnknownLabel, selector)
	}
	return c.byKey[key], nil
}

func IsDefiniteRejection(err error) bool {
	var e *atclient.APIError
	return errors.As(err, &e) && e.StatusCode >= 400 && e.StatusCode < 500 && e.StatusCode != http.StatusRequestTimeout && e.StatusCode != http.StatusTooManyRequests
}
