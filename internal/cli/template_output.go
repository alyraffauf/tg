package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
	"github.com/alyraffauf/tg/internal/template"
)

var errConflictingTemplateFormat = errors.New("--template cannot be used with --json or --markdown")

type (
	templateContextKey struct{}
	templateMetaKey    struct{}
)

type templateRuntime struct {
	config templateConfig
	webURL string
}

type templateMeta struct {
	repo         string
	webURL       string
	isPull       bool
	showComments bool
	showChecks   bool
	readme       string
	writeAction  string
	writeKind    string
	writeName    string
}

func withTemplateRuntime(ctx context.Context, rt templateRuntime) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, templateContextKey{}, rt)
}

func templateRuntimeFromContext(ctx context.Context) templateRuntime {
	if ctx != nil {
		if rt, ok := ctx.Value(templateContextKey{}).(templateRuntime); ok {
			return rt
		}
	}
	return templateRuntime{config: templateConfig{Default: "default"}}
}

func setTemplateMeta(cmd *cobra.Command, meta templateMeta) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	cmd.SetContext(context.WithValue(ctx, templateMetaKey{}, meta))
}

func templateMetaFromCommand(cmd *cobra.Command) templateMeta {
	if cmd != nil && cmd.Context() != nil {
		if meta, ok := cmd.Context().Value(templateMetaKey{}).(templateMeta); ok {
			return meta
		}
	}
	return templateMeta{}
}

type outputKind int

const (
	outputHuman outputKind = iota
	outputJSON
	outputMarkdown
	outputTemplate
)

type resolvedOutputMode struct {
	kind       outputKind
	choice     string
	named      bool
	inline     bool
	explicitMD bool
	config     templateConfig
}

func resolveOutputMode(cmd *cobra.Command) (resolvedOutputMode, error) {
	jsonOutput, _ := cmd.Flags().GetBool("json")
	markdownOutput, _ := cmd.Flags().GetBool("markdown")
	templateFlag, _ := cmd.Flags().GetString("template")
	templateChanged := cmd.Flags().Changed("template")

	if jsonOutput && markdownOutput {
		return resolvedOutputMode{}, errConflictingOutputFormats
	}
	if templateChanged && (jsonOutput || markdownOutput) {
		return resolvedOutputMode{}, errConflictingTemplateFormat
	}

	cfg := templateRuntimeFromContext(cmd.Context()).config
	if jsonOutput {
		return resolvedOutputMode{kind: outputJSON, choice: "json", config: cfg}, nil
	}
	if markdownOutput {
		return resolvedOutputMode{kind: outputMarkdown, choice: "markdown", explicitMD: true, config: cfg}, nil
	}
	if cfg.LoadErr != nil {
		return resolvedOutputMode{}, cfg.LoadErr
	}

	choice := cfg.Default
	if templateChanged {
		choice = templateFlag
	}
	if choice == "" && !templateChanged {
		choice = "default"
	}
	return resolveTemplateChoice(choice, cfg), nil
}

func resolveTemplateChoice(choice string, cfg templateConfig) resolvedOutputMode {
	switch choice {
	case "json":
		return resolvedOutputMode{kind: outputJSON, choice: "json", config: cfg}
	case "markdown":
		return resolvedOutputMode{kind: outputMarkdown, choice: "markdown", named: true, config: cfg}
	case "default":
		return resolvedOutputMode{kind: outputHuman, choice: "default", named: true, config: cfg}
	default:
		if cfg.hasNamedFormat(choice) {
			return resolvedOutputMode{kind: outputTemplate, choice: choice, named: true, config: cfg}
		}
		return resolvedOutputMode{kind: outputTemplate, choice: choice, inline: true, config: cfg}
	}
}

func buildTemplateEngine(cfg templateConfig, formatName string, meta templateMeta) (*template.Engine, *template.Palette, bool) {
	engine := template.NewEngine(tgTemplateSchema())
	for _, a := range template.DefaultAliases() {
		_ = engine.AddAlias(a.Declaration, a.Definition)
	}
	for decl, def := range cfg.Aliases {
		_ = engine.AddAlias(decl, def)
	}
	sources := mergedTemplateSources(cfg, formatName)
	for _, key := range templateDisplayKeys {
		if src, ok := sources[key]; ok {
			engine.SetDisplay(key, src)
		}
	}
	engine.SetConstant("show_comments", template.BoolValue(meta.showComments))
	engine.SetConstant("show_checks", template.BoolValue(meta.showChecks))

	palette := buildTemplatePalette(cfg.Colors)
	allowColor := true
	if def, ok := cfg.Formats[formatName]; ok && def.Color != nil {
		allowColor = *def.Color
	} else if formatName == "markdown" {
		allowColor = false
	}
	return engine, palette, allowColor
}

var uiColorKeyAliases = map[string]string{
	"identifier": "id",
	"muted":      "punct",
	"subtle":     "rest",
	"accent":     "prefix",
	"warning":    "warning heading",
	"error":      "error heading",
}

func buildTemplatePalette(colors map[string]template.StyleSpec) *template.Palette {
	palette := template.DefaultPalette()
	normalized := make(map[string]struct{}, len(colors))
	for key := range colors {
		normalized[normalizeStyleKey(key)] = struct{}{}
	}
	for _, key := range slices.Sorted(maps.Keys(colors)) {
		spec := colors[key]
		if target, ok := uiColorKeyAliases[normalizeStyleKey(key)]; ok {
			if _, explicit := normalized[target]; !explicit {
				_ = palette.AddRule(target, spec)
			}
		}
		_ = palette.AddRule(key, spec)
	}
	return palette
}

func mergedTemplateSources(cfg templateConfig, formatName string) map[string]template.Source {
	sources := make(map[string]template.Source)
	for key, text := range builtinDefaultTemplates() {
		sources[key] = template.Source{Text: text, Origin: "templates.default." + key}
	}
	for _, layer := range []string{"default", formatName} {
		if layer == "" {
			continue
		}
		if def, ok := cfg.Formats[layer]; ok {
			for key, text := range def.Slots {
				sources[key] = template.Source{Text: text, Origin: fmt.Sprintf("templates.%s.%s", layer, key)}
			}
		}
	}
	return sources
}

// preflightWriteTemplate compiles the active template for a write slot before
// performing a mutation, so a bad inline expression or named slot fails without
// leaving a side effect behind.
func preflightWriteTemplate(cmd *cobra.Command, slot slotKey) error {
	return preflightSlottedTemplate(cmd, slot, "Write")
}

// preflightSlottedTemplate compiles the active template for slot against
// typeName before performing a mutation.
func preflightSlottedTemplate(cmd *cobra.Command, slot slotKey, typeName string) error {
	mode, err := resolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.kind == outputJSON {
		return nil
	}
	if mode.kind == outputHuman && !mode.config.hasUserOverrideForSlot("default", slot, "") {
		return nil
	}
	if mode.kind == outputMarkdown && (mode.explicitMD || !mode.config.hasUserOverrideForSlot("markdown", slot, "")) {
		return nil
	}
	formatName := "default"
	if mode.named {
		formatName = mode.choice
	}
	engine, _, _ := buildTemplateEngine(mode.config, formatName, templateMeta{})
	src := template.Source{Text: mode.choice, Origin: "-T template"}
	if !mode.inline {
		sources := mergedTemplateSources(mode.config, formatName)
		s, ok := sources[string(slot)]
		if !ok {
			return fmt.Errorf("template %q has no %q definition", formatName, slot)
		}
		src = s
	}
	_, err = engine.Compile(src, typeName)
	return err
}

// preflightDynamicTemplate compiles an inline -T expression against zero's
// static Go type before running a non-slotted mutation command.
//
//nolint:forbidigo // generic boundary validates inline template against typed domain struct
func preflightDynamicTemplate[T any](cmd *cobra.Command, zero T) error {
	mode, err := resolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.kind != outputTemplate || !mode.inline {
		return nil
	}
	typeName := dynamicTypeName(zero)
	schema, rootType, _, _, err := template.DynamicFromJSON(tgTemplateSchema(), typeName, zero)
	if err != nil {
		return err
	}
	engine := buildDynamicEngine(schema, mode.config, templateMeta{})
	_, err = engine.Compile(template.Source{Text: mode.choice, Origin: "-T template"}, rootType)
	return err
}

// templateUsesField reports whether the active template for slot references field on typeName.
// Returns false for default/json/markdown modes when no custom template override applies.
func templateUsesField(cmd *cobra.Command, slot slotKey, typeName, field string) bool {
	mode, err := resolveOutputMode(cmd)
	if err != nil {
		return false
	}
	if mode.kind == outputJSON {
		return false
	}
	if mode.kind == outputHuman && !mode.config.hasUserOverrideForSlot("default", slot, "") {
		return false
	}
	if mode.kind == outputMarkdown && (mode.explicitMD || !mode.config.hasUserOverrideForSlot("markdown", slot, "")) {
		return false
	}
	meta := templateMetaFromCommand(cmd)
	formatName := "default"
	if mode.named {
		formatName = mode.choice
	}
	engine, _, _ := buildTemplateEngine(mode.config, formatName, meta)
	src := template.Source{Text: mode.choice, Origin: "-T template"}
	if !mode.inline {
		sources := mergedTemplateSources(mode.config, formatName)
		s, ok := sources[string(slot)]
		if !ok {
			return false
		}
		src = s
	}
	tpl, err := engine.Compile(src, typeName)
	if err != nil {
		return false
	}
	return tpl.Uses(typeName, field)
}

type templatePayload struct {
	slot       slotKey
	headerSlot slotKey
	thisType   string
	values     []template.Value
	listing    template.Value
	isList     bool
	warnings   []app.RecordWarning
}

//nolint:forbidigo // dispatches domain results into typed template payloads
func extractTemplatePayload(data any, meta templateMeta) (templatePayload, bool) {
	if p, ok := extractTicketAndRepoPayload(data, meta); ok {
		return p, true
	}
	if p, ok := extractPipelineAndMiscPayload(data, meta); ok {
		return p, true
	}
	return extractWritePayload(data, meta)
}

//nolint:forbidigo // dispatches ticket and repo domain types
func extractTicketAndRepoPayload(data any, meta templateMeta) (templatePayload, bool) {
	switch v := data.(type) {
	case *app.ItemListResult:
		hexes := make([]string, len(v.Items))
		for i, item := range v.Items {
			hexes[i] = item.Head
		}
		commits := template.UniqueCommitIDs(hexes)
		vals := make([]template.Value, len(v.Items))
		for i, item := range v.Items {
			vals[i] = itemToTicketValue(item, commits[i], meta)
		}
		kind := "issues"
		if meta.isPull {
			kind = "pull requests"
		}
		return templatePayload{
			slot:       slotTicketList,
			headerSlot: slotTicketListHeader,
			thisType:   "Ticket",
			values:     vals,
			listing:    listingValue(kind, len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	case *app.ViewResult:
		return templatePayload{
			slot:     slotTicketView,
			thisType: "Ticket",
			values:   []template.Value{viewToTicketValue(v, meta)},
		}, true
	case *app.RepoListResult:
		vals := make([]template.Value, len(v.Items))
		for i, item := range v.Items {
			vals[i] = repoItemValue(item, "", meta.webURL)
		}
		return templatePayload{
			slot:       slotRepoList,
			headerSlot: slotRepoListHeader,
			thisType:   "Repo",
			values:     vals,
			listing:    listingValue("repositories", len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	case *app.RepoItem:
		return templatePayload{
			slot:     slotRepoView,
			thisType: "Repo",
			values:   []template.Value{repoItemValue(*v, meta.readme, meta.webURL)},
		}, true
	case *app.CollaboratorListResult:
		vals := make([]template.Value, len(v.Items))
		for i, c := range v.Items {
			vals[i] = collaboratorValue(c)
		}
		return templatePayload{
			slot:       slotCollaboratorList,
			headerSlot: slotCollaboratorListHeader,
			thisType:   "Collaborator",
			values:     vals,
			listing:    listingValue("collaborators", len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	default:
		return templatePayload{}, false
	}
}

//nolint:forbidigo // dispatches pipeline, string, ssh-key, and auth domain types
func extractPipelineAndMiscPayload(data any, meta templateMeta) (templatePayload, bool) {
	switch v := data.(type) {
	case []app.Pipeline:
		vals := pipelineValues(v, meta.repo, meta.webURL)
		return templatePayload{
			slot:       slotPipelineList,
			headerSlot: slotPipelineListHeader,
			thisType:   "Pipeline",
			values:     vals,
			listing:    listingValue("pipelines", len(vals)),
			isList:     true,
		}, true
	case *app.Pipeline:
		return templatePayload{
			slot:     slotPipelineView,
			thisType: "Pipeline",
			values:   []template.Value{pipelineValue(*v, template.NewCommitID(v.Commit, 8), meta.repo, meta.webURL)},
		}, true
	case *app.StringListResult:
		vals := make([]template.Value, len(v.Items))
		for i, s := range v.Items {
			vals[i] = stringItemValue(s)
		}
		return templatePayload{
			slot:       slotStringList,
			headerSlot: slotStringListHeader,
			thisType:   "StringItem",
			values:     vals,
			listing:    listingValue("strings", len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	case *app.StringViewResult:
		return templatePayload{
			slot:     slotStringView,
			thisType: "StringItem",
			values:   []template.Value{stringViewValue(v)},
		}, true
	case *app.SSHKeyListResult:
		vals := make([]template.Value, len(v.Items))
		for i, k := range v.Items {
			vals[i] = sshKeyValue(k)
		}
		return templatePayload{
			slot:       slotSSHKeyList,
			headerSlot: slotSSHKeyListHeader,
			thisType:   "SSHKey",
			values:     vals,
			listing:    listingValue("ssh keys", len(vals)),
			isList:     true,
			warnings:   v.Warnings,
		}, true
	case []app.AuthAccountResult:
		vals := make([]template.Value, len(v))
		for i, a := range v {
			vals[i] = authAccountValue(a)
		}
		return templatePayload{
			slot:       slotAuthStatus,
			headerSlot: slotAuthStatusHeader,
			thisType:   "Login",
			values:     vals,
			listing:    listingValue("accounts", len(vals)),
			isList:     true,
		}, true
	case *app.AuthStatusResult:
		return templatePayload{
			slot:     slotAuthStatus,
			thisType: "Login",
			values:   []template.Value{authStatusValue(v)},
		}, true
	default:
		return templatePayload{}, false
	}
}

//nolint:forbidigo // dispatches write mutation domain types
func extractWritePayload(data any, meta templateMeta) (templatePayload, bool) {
	if p, ok := extractRecordWritePayload(data, meta); ok {
		return p, true
	}
	return extractRepoWritePayload(data, meta)
}

//nolint:forbidigo // dispatches record and ticket write mutation domain types
func extractRecordWritePayload(data any, meta templateMeta) (templatePayload, bool) {
	switch v := data.(type) {
	case *app.CreatedRecordResult:
		kind := coalesceStr(meta.writeKind, "record")
		action := coalesceStr(meta.writeAction, "created")
		return writePayload(slotCreated, action, kind, v.Rkey, meta.writeName, meta.repo, v.URI, writeTicketWebURL(meta.webURL, kind, meta.repo, v.Rkey), v.CID, "", ""), true
	case *app.UpdatedRecordResult:
		kind := coalesceStr(meta.writeKind, "record")
		action := coalesceStr(meta.writeAction, "updated")
		return writePayload(slotChanged, action, kind, v.Rkey, meta.writeName, meta.repo, v.URI, writeTicketWebURL(meta.webURL, kind, meta.repo, v.Rkey), v.CID, "", ""), true
	case app.UpdatedRecordResult:
		kind := coalesceStr(meta.writeKind, "record")
		action := coalesceStr(meta.writeAction, "updated")
		return writePayload(slotChanged, action, kind, v.Rkey, meta.writeName, meta.repo, v.URI, writeTicketWebURL(meta.webURL, kind, meta.repo, v.Rkey), v.CID, "", ""), true
	case *app.DeletedRecordResult:
		kind := coalesceStr(meta.writeKind, "record")
		action := coalesceStr(meta.writeAction, "deleted")
		return writePayload(slotDeleted, action, kind, v.Rkey, meta.writeName, meta.repo, "", "", "", "", ""), true
	case *app.TicketDeleteResult:
		kind := coalesceStr(meta.writeKind, "ticket")
		action := coalesceStr(meta.writeAction, "deleted")
		return writePayload(slotDeleted, action, kind, v.Rkey, meta.writeName, meta.repo, v.URI, "", "", "", ""), true
	case *app.CommentDeleteResult:
		kind := coalesceStr(meta.writeKind, "comment")
		action := coalesceStr(meta.writeAction, "deleted")
		return writePayload(slotDeleted, action, kind, v.Rkey, meta.writeName, meta.repo, v.URI, "", "", "", ""), true
	case *app.PRUpdateResult:
		return writePayload(slotChanged, "updated", "pull request", v.Rkey, meta.writeName, meta.repo, v.URI, ticketWebURL(meta.webURL, meta.repo, true, v.Rkey), v.CID, "", ""), true
	case *app.StateResult:
		kind := coalesceStr(meta.writeKind, "ticket")
		action := coalesceStr(meta.writeAction, v.State)
		return writePayload(slotChanged, action, kind, v.Rkey, meta.writeName, meta.repo, v.URI, writeTicketWebURL(meta.webURL, kind, meta.repo, v.Rkey), v.CID, v.State, ""), true
	case *app.MergePullResult:
		return writePayload(slotChanged, "merged", "pull request", v.Rkey, "", meta.repo, "", ticketWebURL(meta.webURL, meta.repo, true, v.Rkey), "", "merged", ""), true
	case *app.PRCreateResult:
		rkey := shortRecordKey(v.URI)
		return writePayload(slotCreated, "created", "pull request", rkey, v.Title, meta.repo, v.URI, ticketWebURL(meta.webURL, meta.repo, true, rkey), v.CID, "", v.Head), true
	case *app.SSHKeyAddResult:
		return writePayload(slotCreated, "added", "ssh key", shortRecordKey(v.URI), v.Name, "", v.URI, "", "", "", ""), true
	default:
		return templatePayload{}, false
	}
}

func writeTicketWebURL(webBase, kind, repo, rkey string) string {
	if kind != "issue" && kind != "pull request" {
		return ""
	}
	return ticketWebURL(webBase, repo, kind == "pull request", rkey)
}

//nolint:forbidigo // dispatches repository write mutation domain types
func extractRepoWritePayload(data any, meta templateMeta) (templatePayload, bool) {
	switch v := data.(type) {
	case *app.RepoCreateResult:
		full := v.Handle + "/" + v.Name
		return writePayload(slotCreated, "created", "repository", "", full, full, v.URI, repoWebURL(meta.webURL, v.Handle, v.Name), "", "", v.DefaultBranch), true
	case *app.RepoForkResult:
		full := v.Handle + "/" + v.Name
		return writePayload(slotCreated, "forked", "repository", "", full, full, v.URI, repoWebURL(meta.webURL, v.Handle, v.Name), "", "", ""), true
	case *app.RepoEditResult:
		return writePayload(slotChanged, "edited", "repository", "", meta.repo, meta.repo, v.URI, repoWebURLFromString(meta.webURL, meta.repo), "", "", ""), true
	case *app.RepoDeleteResult:
		return writePayload(slotDeleted, "deleted", "repository", "", meta.repo, meta.repo, v.URI, "", "", "", ""), true
	case *app.RepoDefaultBranchResult:
		return writePayload(slotChanged, "updated", "repository", "", meta.repo, meta.repo, v.URI, repoWebURLFromString(meta.webURL, meta.repo), "", "", v.Branch), true
	default:
		return templatePayload{}, false
	}
}

func repoWebURLFromString(webBase, repo string) string {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return ""
	}
	return repoWebURL(webBase, owner, name)
}

func ticketStateAction(use, state string) string {
	switch use {
	case "close":
		return "closed"
	case "complete":
		return "completed"
	case "reopen":
		return "reopened"
	default:
		return state
	}
}

func writePayload(slot slotKey, action, kind, rkey, name, repo, uri, webURL, cid, state, branch string) templatePayload {
	return templatePayload{
		slot:     slot,
		thisType: "Write",
		values:   []template.Value{writeValue(action, kind, rkey, name, repo, uri, webURL, cid, state, branch)},
	}
}

func coalesceStr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// maybeRenderTemplate checks whether data should be rendered via the template engine.
// Returns (true, err) if handled, or (false, nil) to fall back to the caller's built-in human/markdown renderer.
//
//nolint:forbidigo // generic output boundary forwards domain values to template engine
func maybeRenderTemplate(cmd *cobra.Command, mode resolvedOutputMode, data any) (bool, error) {
	meta := templateMetaFromCommand(cmd)
	if meta.webURL == "" {
		meta.webURL = effectiveWebURL(templateRuntimeFromContext(cmd.Context()).webURL)
	}
	payload, hasSlot := extractTemplatePayload(data, meta)

	switch mode.kind {
	case outputJSON:
		return false, nil
	case outputHuman:
		if !hasSlot || !mode.config.hasUserOverrideForSlot("default", payload.slot, payload.headerSlot) {
			return false, nil
		}
		return true, renderSlottedTemplate(cmd, mode, "default", payload, meta)
	case outputMarkdown:
		if mode.explicitMD || !hasSlot || !mode.config.hasUserOverrideForSlot("markdown", payload.slot, payload.headerSlot) {
			return false, nil
		}
		return true, renderSlottedTemplate(cmd, mode, "markdown", payload, meta)
	case outputTemplate:
		if hasSlot {
			formatName := "default"
			if mode.named {
				formatName = mode.choice
			}
			return true, renderSlottedTemplate(cmd, mode, formatName, payload, meta)
		}
		if mode.inline {
			return true, renderDynamicInlineTemplate(cmd, mode, data, meta)
		}
		// Named template on a command without a dedicated slot falls back to default human rendering.
		return false, nil
	}
	return false, nil
}

func renderSlottedTemplate(cmd *cobra.Command, mode resolvedOutputMode, formatName string, payload templatePayload, meta templateMeta) error {
	engine, palette, allowColor := buildTemplateEngine(mode.config, formatName, meta)
	sources := mergedTemplateSources(mode.config, formatName)

	var itemSrc template.Source
	if mode.inline {
		itemSrc = template.Source{Text: mode.choice, Origin: "-T template"}
	} else {
		var ok bool
		itemSrc, ok = sources[string(payload.slot)]
		if !ok {
			return fmt.Errorf("template %q has no %q definition", formatName, payload.slot)
		}
	}
	itemTpl, err := engine.Compile(itemSrc, payload.thisType)
	if err != nil {
		return err
	}

	var headerTpl *template.Template
	if !mode.inline && payload.isList && payload.headerSlot != "" {
		if hSrc, ok := sources[string(payload.headerSlot)]; ok {
			headerTpl, err = engine.Compile(hSrc, "Listing")
			if err != nil {
				return err
			}
		}
	}

	renderRecordWarnings(cmd.ErrOrStderr(), payload.warnings)
	return writeRenderedTemplate(cmd.OutOrStdout(), headerTpl, itemTpl, payload.listing, payload.values, payload.isList, palette, allowColor)
}

//nolint:forbidigo // dynamic JSON reflection fallback for non-slotted commands
func dynamicTypeName(data any) string {
	typeName := "Value"
	if t := reflect.TypeOf(data); t != nil {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Name() != "" {
			typeName = t.Name()
		}
	}
	return typeName
}

func buildDynamicEngine(schema *template.Schema, cfg templateConfig, meta templateMeta) *template.Engine {
	engine := template.NewEngine(schema)
	for _, a := range template.DefaultAliases() {
		_ = engine.AddAlias(a.Declaration, a.Definition)
	}
	for decl, def := range cfg.Aliases {
		_ = engine.AddAlias(decl, def)
	}
	for _, key := range templateDisplayKeys {
		if text, ok := builtinDefaultTemplates()[key]; ok {
			engine.SetDisplay(key, template.Source{Text: text, Origin: "templates.default." + key})
		}
	}
	engine.SetConstant("show_comments", template.BoolValue(meta.showComments))
	engine.SetConstant("show_checks", template.BoolValue(meta.showChecks))
	return engine
}

//nolint:forbidigo // dynamic JSON reflection fallback for non-slotted commands
func renderDynamicInlineTemplate(cmd *cobra.Command, mode resolvedOutputMode, data any, meta templateMeta) error {
	schema, rootType, values, isList, err := template.DynamicFromJSON(tgTemplateSchema(), dynamicTypeName(data), data)
	if err != nil {
		return err
	}
	engine := buildDynamicEngine(schema, mode.config, meta)
	tpl, err := engine.Compile(template.Source{Text: mode.choice, Origin: "-T template"}, rootType)
	if err != nil {
		return err
	}
	palette := buildTemplatePalette(mode.config.Colors)
	return writeRenderedTemplate(cmd.OutOrStdout(), nil, tpl, template.Value{}, values, isList, palette, true)
}

func writeRenderedTemplate(
	writer io.Writer,
	headerTpl, itemTpl *template.Template,
	listing template.Value,
	values []template.Value,
	isList bool,
	palette *template.Palette,
	allowColor bool,
) error {
	var doc template.Styled
	if isList {
		if len(values) > 0 {
			if headerTpl != nil {
				doc = doc.Append(headerTpl.Render(listing))
			}
			for _, v := range values {
				rendered := itemTpl.Render(v)
				needsNL := !rendered.EndsWithNewline()
				doc = doc.Append(rendered)
				if needsNL {
					doc = doc.AppendString("\n")
				}
			}
		}
	} else if len(values) > 0 {
		rendered := itemTpl.Render(values[0])
		doc = doc.Append(rendered)
		if !rendered.EndsWithNewline() {
			doc = doc.AppendString("\n")
		}
	}

	caps := detectTerminalCaps(writer)
	opts := template.RenderOptions{
		Color: allowColor && caps.colorEnabled,
		Links: allowColor && caps.hyperlinksEnabled,
		Width: caps.width,
		Gap:   2,
	}
	rendered := template.Render(doc, palette, opts)
	_, err := io.WriteString(writer, rendered)
	return err
}

func validateExplicitTemplateSyntax(cmd *cobra.Command) error {
	mode, err := resolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if !mode.inline {
		return nil
	}
	engine, _, _ := buildTemplateEngine(mode.config, "default", templateMeta{})
	return engine.ValidateSyntax(template.Source{Text: mode.choice, Origin: "-T template"})
}

func completeTemplateFlag(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	cfg := templateRuntimeFromContext(cmd.Context()).config
	var matches []string
	for _, name := range cfg.formatNames() {
		if strings.HasPrefix(name, toComplete) {
			matches = append(matches, name)
		}
	}
	return matches, cobra.ShellCompDirectiveNoFileComp
}
