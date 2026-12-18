package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/rivo/uniseg"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

const (
	maxLabelNameGraphemes = 64
	maxLabelNameBytes     = 640
	maxLabelKeyBytes      = 64
)

// LabelListOptions configures repository label definition listings.
type LabelListOptions struct {
	Limit int64
	Order string // "asc" or "desc"
}

// CreateLabelInput defines a new repository label definition.
type CreateLabelInput struct {
	Target Target
	Name   string
	Key    string // optional; derived from Name when empty
	Color  string // optional; hex color with or without leading #
}

// EditLabelInput updates an existing repository label definition.
type EditLabelInput struct {
	Target      Target
	Selector    string // label name, key, or AT-URI
	Name        *string
	Color       *string
	ClearColor  bool
	ExpectedCID string
}

// DeleteLabelInput deletes an existing repository label definition.
type DeleteLabelInput struct {
	Target      Target
	Selector    string // label name, key, or AT-URI
	ExpectedCID string
}

// DeriveLabelKey turns a label display name into its default record key slug,
// matching the official tangled CLI: lowercase ASCII letters, digits, '.', '_',
// '~', and '-' are kept, other runs become a single '-', leading/trailing '-'
// are trimmed, and the result is bounded to 64 bytes.
func DeriveLabelKey(name string) (string, error) {
	var builder strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if isSlugChar(r) {
			builder.WriteRune(r)
			lastDash = r == '-'
			continue
		}
		if builder.Len() > 0 && !lastDash {
			builder.WriteByte('-')
			lastDash = true
		}
	}
	slug := strings.Trim(builder.String(), "-")
	if len(slug) > maxLabelKeyBytes {
		slug = strings.TrimRight(slug[:maxLabelKeyBytes], "-")
	}
	if slug == "" || validateLabelKey(slug) != nil {
		return "", fmt.Errorf("cannot derive a label key from name %q; pass --key explicitly", name)
	}
	return slug, nil
}

func isSlugChar(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '~' || r == '-'
}

func validateLabelName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("label name must not be empty")
	}
	if len(name) > maxLabelNameBytes {
		return fmt.Errorf("label name exceeds %d bytes", maxLabelNameBytes)
	}
	if uniseg.GraphemeClusterCount(name) > maxLabelNameGraphemes {
		return fmt.Errorf("label name exceeds %d characters", maxLabelNameGraphemes)
	}
	return nil
}

func validateLabelKey(key string) error {
	if key == "" {
		return errors.New("label key must not be empty")
	}
	if len(key) > maxLabelKeyBytes {
		return fmt.Errorf("label key exceeds %d bytes", maxLabelKeyBytes)
	}
	for i := range len(key) {
		if !isLabelKeyByte(key[i]) {
			return fmt.Errorf("invalid label key %q: use ASCII letters, digits, or . - _ ~ : characters", key)
		}
	}
	if _, err := syntax.ParseRecordKey(key); err != nil {
		return fmt.Errorf("invalid label key %q: %w", key, err)
	}
	if _, err := syntax.ParseDID(key); err == nil {
		return fmt.Errorf("invalid label key %q: label keys cannot be DIDs", key)
	}
	return nil
}

func isLabelKeyByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '.' || b == '-' || b == '_' || b == '~' || b == ':'
}

func normalizeLabelColor(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	hex := strings.TrimPrefix(trimmed, "#")
	switch len(hex) {
	case 3, 4, 6, 8:
	default:
		return "", fmt.Errorf("invalid label color %q: use a hex color such as a855f7, #a855f7, or #a5f", raw)
	}
	for i := range len(hex) {
		if !isASCIIHexDigit(hex[i]) {
			return "", fmt.Errorf("invalid label color %q: use a hex color such as a855f7, #a855f7, or #a5f", raw)
		}
	}
	return "#" + strings.ToUpper(hex), nil
}

func isASCIIHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// ListLabels lists repository label definitions.
func (s *Service) ListLabels(ctx context.Context, t Target, opts LabelListOptions) (*LabelListResult, error) {
	if opts.Limit < 0 {
		return nil, errors.New("label list limit must be positive")
	}
	if opts.Order != "" && opts.Order != "asc" && opts.Order != "desc" {
		return nil, fmt.Errorf("invalid list order %q (valid: asc, desc)", opts.Order)
	}
	if s.readVia == "knot" {
		return s.listLabelsDirectViaKnot(ctx, t, opts)
	}
	repoDID, err := s.repoDID(ctx, t)
	if err != nil {
		return nil, err
	}
	list, err := s.appview.ListLabelDefinitionsWithOptions(ctx, repoDID, tangled.LabelDefinitionListOpts{
		MaxItems: opts.Limit,
		Order:    opts.Order,
	})
	if err != nil {
		return nil, fmt.Errorf("list labels for %q: %w", t.String(), err)
	}
	items := make([]LabelDefinition, 0, len(list.Items))
	for _, def := range list.Items {
		items = append(items, labelDefinitionItem(def))
	}
	return &LabelListResult{
		Items:    items,
		Total:    list.Total,
		Warnings: recordWarnings(list.Warnings),
	}, nil
}

func labelDefinitionItem(def tangled.LabelDefinition) LabelDefinition {
	return LabelDefinition{
		Key:       def.Key,
		Name:      def.Name,
		Color:     def.Color,
		URI:       def.URI,
		CID:       def.CID,
		CreatedAt: def.CreatedAt,
	}
}

type directLabelEntry struct {
	def       tangled.LabelDefinition
	createdAt time.Time
	hasTime   bool
}

func (s *Service) listLabelsDirectViaKnot(ctx context.Context, t Target, opts LabelListOptions) (*LabelListResult, error) {
	repo, err := s.resolveRepoDirectViaKnot(ctx, t)
	if err != nil {
		return nil, err
	}
	entries, warnings, err := s.collectKnotLabelDefinitions(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list labels for %q: %w", t.String(), err)
	}
	sortDirectKnotLabels(entries, opts.Order)
	total := int64(len(entries))
	items := make([]LabelDefinition, 0, len(entries))
	for _, entry := range entries {
		items = append(items, labelDefinitionItem(entry.def))
		if opts.Limit > 0 && int64(len(items)) >= opts.Limit {
			break
		}
	}
	return &LabelListResult{
		Items:    items,
		Total:    &total,
		Warnings: warnings,
	}, nil
}

func (s *Service) collectKnotLabelDefinitions(ctx context.Context, repo *tangled.Repo) ([]directLabelEntry, []RecordWarning, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	reader, err := s.knotReaderForHost(ctx, repo.Value.Knot, repoDID, repo.IsPrivate(), "com.atproto.repo.listRecords")
	if err != nil {
		return nil, nil, err
	}
	var entries []directLabelEntry
	var warnings []RecordWarning
	seenCursors := make(map[string]bool)
	cursor := ""
	for range maxRecordHistoryPages {
		page, pageErr := reader.ListRecords(ctx, repoDID, tangled.LabelDefinitionCollection, atproto.ListRecordsOpts{
			Limit:  100,
			Cursor: cursor,
		})
		if pageErr != nil {
			return nil, nil, pageErr
		}
		for _, rec := range page.Records {
			entry, decodeErr := decodeKnotLabelRecord(repoDID, rec)
			if decodeErr != nil {
				warnings = append(warnings, RecordWarning{URI: rec.URI, Error: fmt.Sprintf("invalid label definition: %v", decodeErr)})
				continue
			}
			entries = append(entries, entry)
		}
		nextCursor, done, cursorErr := nextPaginationCursor(page.Cursor, len(page.Records), seenCursors, "knot label")
		if cursorErr != nil {
			return nil, nil, cursorErr
		}
		if done {
			return entries, warnings, nil
		}
		cursor = nextCursor
	}
	return nil, nil, fmt.Errorf("knot label list exceeded %d pages", maxRecordHistoryPages)
}

func decodeKnotLabelRecord(repoDID string, rec atproto.RecordItem) (directLabelEntry, error) {
	parsed, err := syntax.ParseATURI(rec.URI)
	if err != nil {
		return directLabelEntry{}, err
	}
	if parsed.Authority().String() != repoDID || parsed.Collection().String() != tangled.LabelDefinitionCollection || parsed.RecordKey() == "" {
		return directLabelEntry{}, fmt.Errorf("URI is not a definition in repository %s", repoDID)
	}
	raw, err := json.Marshal(rec.Value)
	if err != nil {
		return directLabelEntry{}, err
	}
	var value struct {
		Type      string `json:"$type"`
		Name      string `json:"name"`
		Color     string `json:"color"`
		CreatedAt string `json:"createdAt"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return directLabelEntry{}, err
	}
	if value.Type != "" && value.Type != tangled.LabelDefinitionCollection {
		return directLabelEntry{}, fmt.Errorf("unexpected record type %q", value.Type)
	}
	if value.Name == "" {
		return directLabelEntry{}, errors.New("definition has no name")
	}
	parsedTime, timeErr := time.Parse(time.RFC3339Nano, value.CreatedAt)
	return directLabelEntry{
		def: tangled.LabelDefinition{
			URI:       rec.URI,
			CID:       rec.CID,
			Key:       parsed.RecordKey().String(),
			Name:      value.Name,
			Color:     value.Color,
			CreatedAt: value.CreatedAt,
		},
		createdAt: parsedTime,
		hasTime:   timeErr == nil,
	}, nil
}

func sortDirectKnotLabels(entries []directLabelEntry, order string) {
	asc := order == "asc"
	slices.SortStableFunc(entries, func(a, b directLabelEntry) int {
		if a.hasTime && b.hasTime {
			if c := a.createdAt.Compare(b.createdAt); c != 0 {
				if asc {
					return c
				}
				return -c
			}
		} else if a.hasTime != b.hasTime {
			if a.hasTime {
				return -1
			}
			return 1
		}
		if asc {
			return cmp.Compare(a.def.URI, b.def.URI)
		}
		return cmp.Compare(b.def.URI, a.def.URI)
	})
}

// CreateLabel creates a new repository label definition on the repository's knot.
func (s *Service) CreateLabel(ctx context.Context, input CreateLabelInput) (*LabelMutationResult, error) {
	if err := validateLabelName(input.Name); err != nil {
		return nil, err
	}
	key := input.Key
	if key == "" {
		derived, err := DeriveLabelKey(input.Name)
		if err != nil {
			return nil, err
		}
		key = derived
	}
	if err := validateLabelKey(key); err != nil {
		return nil, err
	}
	color := ""
	if input.Color != "" {
		normalized, err := normalizeLabelColor(input.Color)
		if err != nil {
			return nil, err
		}
		color = normalized
	}
	repo, err := s.resolveNativeSocialRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	// The Knot ignores the client-supplied createdAt and stamps its own server
	// timestamp into the stored record, so omit the unverified local value from
	// the returned result.
	record := buildLabelDefinitionRecord(input.Name, color, nowString())
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.createRecord", map[string]any{
		"collection": tangled.LabelDefinitionCollection,
		"rkey":       key,
		"record":     record,
	})
	if err != nil {
		return nil, err
	}
	return &LabelMutationResult{
		Key:      key,
		Name:     input.Name,
		Color:    color,
		URI:      receipt.URI,
		CID:      receipt.CID,
		Warnings: warnings,
	}, nil
}

// EditLabel updates the display name or background color of a repository label definition.
func (s *Service) EditLabel(ctx context.Context, input EditLabelInput) (*LabelMutationResult, error) {
	nextName, nextColor, clearColor, err := validateEditLabelInput(input)
	if err != nil {
		return nil, err
	}
	repo, err := s.resolveNativeSocialRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	key, existing, err := s.resolveAndLoadLabelDefinition(ctx, repo, input.Selector)
	if err != nil {
		return nil, err
	}
	if input.ExpectedCID != "" && existing.CID != input.ExpectedCID {
		return nil, errors.New("label changed since the expected CID; read it before retrying")
	}

	updatedName := existing.Name
	if nextName != nil {
		updatedName = *nextName
	}
	updatedColor := existing.Color
	switch {
	case clearColor:
		updatedColor = ""
	case nextColor != nil:
		updatedColor = *nextColor
	}

	if updatedName == existing.Name && updatedColor == existing.Color {
		return &LabelMutationResult{
			Key:       key,
			Name:      existing.Name,
			Color:     existing.Color,
			URI:       existing.URI,
			CID:       existing.CID,
			CreatedAt: existing.CreatedAt,
		}, nil
	}

	recordCreatedAt := existing.CreatedAt
	if recordCreatedAt == "" {
		recordCreatedAt = nowString()
	}
	record := buildLabelDefinitionRecord(updatedName, updatedColor, recordCreatedAt)
	receipt, warnings, err := s.socialProcedure(ctx, repo, "com.atproto.repo.putRecord", map[string]any{
		"collection": tangled.LabelDefinitionCollection,
		"rkey":       key,
		"swapRecord": existing.CID,
		"record":     record,
	})
	if err != nil {
		return nil, err
	}
	return &LabelMutationResult{
		Key:       key,
		Name:      updatedName,
		Color:     updatedColor,
		URI:       receipt.URI,
		CID:       receipt.CID,
		CreatedAt: existing.CreatedAt,
		Warnings:  warnings,
	}, nil
}

func validateEditLabelInput(input EditLabelInput) (name, color *string, clearColor bool, err error) {
	if strings.TrimSpace(input.Selector) == "" {
		return nil, nil, false, errors.New("label name or key is required")
	}
	if input.Name == nil && input.Color == nil && !input.ClearColor {
		return nil, nil, false, errors.New("nothing to edit")
	}
	if input.Color != nil && input.ClearColor {
		return nil, nil, false, errors.New("cannot combine --color and --clear-color")
	}
	if input.Name != nil {
		if err = validateLabelName(*input.Name); err != nil {
			return nil, nil, false, err
		}
		value := *input.Name
		name = &value
	}
	clearColor = input.ClearColor
	if input.Color != nil {
		if *input.Color == "" {
			clearColor = true
		} else {
			normalized, colorErr := normalizeLabelColor(*input.Color)
			if colorErr != nil {
				return nil, nil, false, colorErr
			}
			color = &normalized
		}
	}
	return name, color, clearColor, nil
}

// DeleteLabel removes a repository label definition. Deleted keys are retired
// by the knot and cannot be reused.
func (s *Service) DeleteLabel(ctx context.Context, input DeleteLabelInput) (*LabelDeleteResult, error) {
	if strings.TrimSpace(input.Selector) == "" {
		return nil, errors.New("label name or key is required")
	}
	repo, err := s.resolveNativeSocialRepo(ctx, input.Target)
	if err != nil {
		return nil, err
	}
	key, existing, err := s.resolveAndLoadLabelDefinition(ctx, repo, input.Selector)
	if err != nil {
		return nil, err
	}
	if input.ExpectedCID != "" && existing.CID != input.ExpectedCID {
		return nil, errors.New("label changed since the expected CID; read it before retrying")
	}
	if err = s.deleteGuardedSocialRecord(ctx, repo, tangled.LabelDefinitionCollection, key, existing.CID); err != nil {
		return nil, err
	}
	return &LabelDeleteResult{
		Key:  key,
		Name: existing.Name,
		URI:  existing.URI,
	}, nil
}

func buildLabelDefinitionRecord(name, color, createdAt string) map[string]any {
	record := map[string]any{
		"$type":     tangled.LabelDefinitionCollection,
		"name":      name,
		"createdAt": createdAt,
	}
	if color != "" {
		record["color"] = color
	}
	return record
}

func (s *Service) resolveAndLoadLabelDefinition(ctx context.Context, repo *tangled.Repo, selector string) (string, *tangled.LabelDefinition, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	if strings.HasPrefix(selector, "at://") {
		key, err := parseLabelDefinitionURI(repoDID, selector)
		if err != nil {
			return "", nil, err
		}
		existing, err := s.loadKnotLabelDefinition(ctx, repo, key)
		if err != nil {
			return "", nil, err
		}
		return key, existing, nil
	}

	// Always resolve mutable display names and ambiguity against the Knot's
	// current records so a lagging Bobbin index cannot misroute an edit or delete.
	catalog, err := s.loadKnotLabelCatalogForMutation(ctx, repo)
	if err != nil {
		return "", nil, fmt.Errorf("read label definitions from knot: %w", err)
	}
	key, found, err := catalog.resolveDefinitionSelector(selector)
	if err != nil {
		return "", nil, err
	}
	if !found {
		return "", nil, fmt.Errorf("%w %q", ErrUnknownLabel, selector)
	}
	def := catalog.byKey[key]
	if def.CID != "" {
		return key, &def, nil
	}
	existing, err := s.loadKnotLabelDefinition(ctx, repo, key)
	if err != nil {
		return "", nil, err
	}
	return key, existing, nil
}

func parseLabelDefinitionURI(repoDID, rawURI string) (string, error) {
	parsed, err := syntax.ParseATURI(rawURI)
	if err != nil {
		return "", fmt.Errorf("invalid label URI %q: %w", rawURI, err)
	}
	if parsed.Authority().String() != repoDID || parsed.Collection().String() != tangled.LabelDefinitionCollection || parsed.RecordKey() == "" {
		return "", fmt.Errorf("label URI %q does not belong to repository %s", rawURI, repoDID)
	}
	return parsed.RecordKey().String(), nil
}

func (s *Service) loadKnotLabelCatalogForMutation(ctx context.Context, repo *tangled.Repo) (labelCatalog, error) {
	repoDID := stringValue(repo.Value.RepoDid)
	entries, warnings, err := s.collectKnotLabelDefinitions(ctx, repo)
	if err != nil {
		return labelCatalog{}, err
	}
	if len(warnings) > 0 {
		return labelCatalog{}, fmt.Errorf("%w: %s", ErrIncompleteLabelCatalog, warnings[0].Error)
	}
	defs := make([]tangled.LabelDefinition, 0, len(entries))
	for _, entry := range entries {
		defs = append(defs, entry.def)
	}
	return newLabelCatalog(repoDID, defs), nil
}

func (c labelCatalog) resolveDefinitionSelector(selector string) (string, bool, error) {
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

func (c labelCatalog) resolveExactSelector(selector string) (string, bool, error) {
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

func (s *Service) loadKnotLabelDefinition(ctx context.Context, repo *tangled.Repo, key string) (*tangled.LabelDefinition, error) {
	reader, err := s.knotReader(ctx, repo)
	if err != nil {
		return nil, err
	}
	repoDID := stringValue(repo.Value.RepoDid)
	found, err := reader.GetRecord(ctx, repoDID, tangled.LabelDefinitionCollection, key)
	if err != nil {
		return nil, err
	}
	if found.CID == nil {
		return nil, errors.New("knot response omitted record CID")
	}
	raw, err := json.Marshal(found.Value)
	if err != nil {
		return nil, err
	}
	var value struct {
		Type      string `json:"$type"`
		Name      string `json:"name"`
		Color     string `json:"color"`
		CreatedAt string `json:"createdAt"`
	}
	if err = json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	if value.Type != "" && value.Type != tangled.LabelDefinitionCollection {
		return nil, errors.New("record is not a label definition")
	}
	if value.Name == "" {
		return nil, errors.New("label definition has no name")
	}
	return &tangled.LabelDefinition{
		URI:       found.URI,
		CID:       found.CID.String(),
		Key:       key,
		Name:      value.Name,
		Color:     value.Color,
		CreatedAt: value.CreatedAt,
	}, nil
}
