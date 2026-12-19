// Package termui handles command configuration, terminal presentation and structured output.
package termui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bluesky-social/indigo/atproto/syntax"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
)

var ErrConflictingOutputFormats = errors.New("--json and --markdown cannot be used together")

func IsQuiet(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	quiet, _ := cmd.Flags().GetBool("quiet")
	return quiet
}

func CommandWarningWriter(cmd *cobra.Command) io.Writer {
	if IsQuiet(cmd) {
		return io.Discard
	}
	return cmd.ErrOrStderr()
}

func PrintCommandNotice(cmd *cobra.Command, message string) {
	if IsQuiet(cmd) {
		return
	}
	_, _ = fmt.Fprintln(cmd.ErrOrStderr(), message)
}

func RenderCommandWarning(cmd *cobra.Command, message string) {
	if IsQuiet(cmd) {
		return
	}
	RenderWarning(cmd.ErrOrStderr(), message)
}

func RenderCommandRecordWarnings(cmd *cobra.Command, warnings []backend.RecordWarning) {
	if IsQuiet(cmd) {
		return
	}
	RenderRecordWarnings(cmd.ErrOrStderr(), warnings)
}

func RenderWarning(writer io.Writer, message string) {
	RenderWarnings(writer, []string{message})
}

func RenderWarnings(writer io.Writer, warnings []string) {
	if len(warnings) == 0 {
		return
	}
	theme := ThemeFor(writer)
	prefix := "warning:"
	if theme.Caps.ColorEnabled {
		prefix = theme.Warning.Render(prefix)
	}
	for _, warning := range warnings {
		_ = WriteStyledWithCaps(writer, theme.Caps, fmt.Sprintf("%s %s\n", prefix, warning))
	}
}

func RenderRecordWarnings(writer io.Writer, warnings []backend.RecordWarning) {
	if len(warnings) == 0 {
		return
	}
	messages := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning.URI == "" {
			messages = append(messages, warning.Error)
			continue
		}
		messages = append(messages, fmt.Sprintf("%s: %s", warning.URI, warning.Error))
	}
	RenderWarnings(writer, messages)
}

// Output dispatches structured data to JSON (when --json is set), raw Markdown
// (when --markdown is set), or a human-readable renderer.
//
//nolint:forbidigo // generic output boundary forwards domain values to JSON/Markdown/human renderers
func Output[T any](cmd *cobra.Command, data T, human func(T)) error {
	return OutputWithMarkdown(cmd, data, nil, human)
}

// OutputStatus dispatches structured data like output, suppressing the human
// status confirmation renderer when --quiet is active.
//
//nolint:forbidigo // generic output boundary forwards domain values to JSON/Markdown/human renderers
func OutputStatus[T any](cmd *cobra.Command, data T, human func(T)) error {
	return OutputWithMarkdown(cmd, data, nil, func(value T) {
		if IsQuiet(cmd) {
			return
		}
		human(value)
	})
}

// OutputPaged dispatches structured data like output, piping human-readable
// terminal output through the configured pager when enabled.
//
//nolint:forbidigo // generic output boundary forwards domain values to JSON/Markdown/human renderers
func OutputPaged[T any](cmd *cobra.Command, data T, human func(T)) error {
	return OutputWithMarkdownPaged(cmd, data, nil, human)
}

// OutputWithMarkdownPaged dispatches JSON, raw Markdown, template, or paged human output.
//
//nolint:forbidigo // generic output boundary forwards domain values to JSON/Markdown/template/human renderers
func OutputWithMarkdownPaged[T any](cmd *cobra.Command, data T, markdown func(io.Writer, T) error, human func(T)) error {
	mode, err := ResolveOutputMode(cmd)
	if err != nil {
		return err
	}
	if mode.Kind != OutputHuman {
		return OutputWithMarkdown(cmd, data, markdown, human)
	}
	origOut := cmd.OutOrStdout()
	ui := UISettingsFromCommand(cmd)
	if !ui.Pager.Enabled() || !IsTerminalWriter(origOut) {
		return OutputWithMarkdown(cmd, data, markdown, human)
	}
	//nolint:forbidigo // generic type assertion checks optional MutationWarnings interface
	if result, ok := any(data).(interface{ MutationWarnings() []string }); ok {
		RenderWarnings(CommandWarningWriter(cmd), result.MutationWarnings())
	}
	buf := newPagerBuffer(origOut, ui.Pager)
	cmd.SetOut(buf)
	defer cmd.SetOut(origOut)
	if human != nil {
		human(data)
	}
	cmd.SetOut(origOut)
	return buf.flush(cmd, ui.Pager)
}

// RenderJSON writes indented JSON to writer. Interactive color terminals
// receive syntax-highlighted output with identical text content; piped,
// redirected, and NO_COLOR streams receive plain JSON unchanged for consumers.
//
//nolint:forbidigo // JSON serialization boundary accepts any domain result
func RenderJSON(writer io.Writer, data any) error {
	caps := DetectJSONTerminalCaps(writer)
	if !caps.ColorEnabled {
		enc := json.NewEncoder(writer)
		enc.SetIndent("", "  ")
		return enc.Encode(data)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil {
		return err
	}
	return WriteStyledWithCaps(writer, caps, HighlightJSON(buf.String(), NewTheme(caps)))
}

// HighlightJSON colors JSON tokens without changing any non-ANSI character, so
// stripping ANSI escapes reproduces raw verbatim.
func HighlightJSON(raw string, theme UITheme) string {
	if !theme.Caps.ColorEnabled {
		return raw
	}

	var out strings.Builder
	out.Grow(len(raw) * 2)

	for i := 0; i < len(raw); {
		rendered, next := highlightJSONToken(raw, i, theme)
		out.WriteString(rendered)
		i = next
	}

	return out.String()
}

func highlightJSONToken(raw string, i int, theme UITheme) (string, int) {
	ch := raw[i]
	switch {
	case isJSONSpace(ch):
		end := scanJSONSpace(raw, i)
		return raw[i:end], end
	case isJSONPunct(ch):
		return theme.jsonPunct.Render(raw[i : i+1]), i + 1
	case ch == '"':
		end := scanJSONString(raw, i)
		token := raw[i:end]
		if isObjectKey(raw, end) {
			return theme.jsonKey.Render(token), end
		}
		return theme.jsonString.Render(token), end
	case isJSONNumberStart(ch):
		end := scanJSONNumber(raw, i)
		return theme.jsonNumber.Render(raw[i:end]), end
	case strings.HasPrefix(raw[i:], "true"):
		return theme.jsonBool.Render("true"), i + 4
	case strings.HasPrefix(raw[i:], "false"):
		return theme.jsonBool.Render("false"), i + 5
	case strings.HasPrefix(raw[i:], "null"):
		return theme.jsonNull.Render("null"), i + 4
	default:
		return raw[i : i+1], i + 1
	}
}

func isJSONPunct(ch byte) bool {
	switch ch {
	case '{', '}', '[', ']', ':', ',':
		return true
	default:
		return false
	}
}

func isJSONNumberStart(ch byte) bool {
	return ch == '-' || (ch >= '0' && ch <= '9')
}

func scanJSONSpace(raw string, start int) int {
	i := start
	for i < len(raw) && isJSONSpace(raw[i]) {
		i++
	}
	return i
}

func isJSONSpace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r'
}

func scanJSONString(raw string, start int) int {
	i := start + 1
	for i < len(raw) {
		switch raw[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1
		default:
			i++
		}
	}
	return len(raw)
}

func isObjectKey(raw string, afterString int) bool {
	i := afterString
	for i < len(raw) && isJSONSpace(raw[i]) {
		i++
	}
	return i < len(raw) && raw[i] == ':'
}

func scanJSONNumber(raw string, start int) int {
	i := start
	for i < len(raw) {
		ch := raw[i]
		if (ch >= '0' && ch <= '9') || ch == '-' || ch == '+' || ch == '.' || ch == 'e' || ch == 'E' {
			i++
			continue
		}
		break
	}
	return i
}

const pagerCancelWaitDelay = 500 * time.Millisecond

type terminalBackedWriter interface {
	terminalTarget() io.Writer
}

type terminalBuffer struct {
	bytes.Buffer

	target         io.Writer
	implicitPager  bool
	directGraphics bool
}

func newPagerBuffer(target io.Writer, pager PagerConfig) *terminalBuffer {
	return &terminalBuffer{target: target, implicitPager: pager.implicit}
}

func (b *terminalBuffer) fits() bool {
	counter := TransientOutput{width: terminalWidthFor(b.target)}
	if !b.implicitPager || counter.width <= 0 {
		return false
	}
	counter.count(b.Bytes())
	return counter.occupiedRows() < terminalHeight(b.target)
}

func (b *terminalBuffer) flush(cmd *cobra.Command, pager PagerConfig) error {
	if b.directGraphics {
		_, err := b.WriteTo(b.target)
		return err
	}
	return WritePaged(cmd.Context(), pager, b.Bytes(), b.target, cmd.ErrOrStderr())
}

func NewTerminalBuffer(target io.Writer) *terminalBuffer {
	return &terminalBuffer{target: target}
}

func (b *terminalBuffer) terminalTarget() io.Writer {
	return b.target
}

func WriteDiffOutput(cmd *cobra.Command, patch []byte) error {
	ui := UISettingsFromCommand(cmd)
	if err := WritePaged(cmd.Context(), ui.DiffPager, patch, cmd.OutOrStdout(), cmd.ErrOrStderr()); err != nil {
		return fmt.Errorf("write patch: %w", err)
	}
	return nil
}

func WritePaged(ctx context.Context, pager PagerConfig, data []byte, stdout, stderr io.Writer) error {
	if len(data) == 0 {
		return nil
	}
	if !pager.Enabled() || !IsTerminalWriter(stdout) {
		_, err := stdout.Write(data)
		return err
	}
	ok, err := runPager(ctx, pager.Program, data, stdout, stderr)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	_, err = stdout.Write(data)
	return err
}

func runPager(ctx context.Context, program ProgramSpec, data []byte, stdout, stderr io.Writer) (bool, error) {
	command := program.CommandContext(ctx)
	command.Stdout = stdout
	command.Stderr = stderr
	command.WaitDelay = pagerCancelWaitDelay
	if _, ok := LookupEnv("LESS"); !ok {
		command.Env = append(os.Environ(), "LESS=FRX")
	}

	stdin, err := command.StdinPipe()
	if err != nil {
		RenderWarning(stderr, fmt.Sprintf("could not run pager %q: %v", program.String(), err))
		return false, nil
	}
	if err := command.Start(); err != nil {
		_ = stdin.Close()
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		RenderWarning(stderr, fmt.Sprintf("could not run pager %q: %v", program.String(), err))
		return false, nil
	}

	closeStdin := sync.OnceValue(stdin.Close)
	stopCancel := context.AfterFunc(ctx, func() { _ = closeStdin() })
	_, writeErr := stdin.Write(data)
	stopCancel()
	closeErr := closeStdin()
	waitErr := command.Wait()

	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if writeErr != nil && !isBrokenPipeError(writeErr) {
		RenderWarning(stderr, fmt.Sprintf("pager %q failed, printing directly", program.String()))
		return false, nil
	}
	if closeErr != nil && !isBrokenPipeError(closeErr) {
		RenderWarning(stderr, fmt.Sprintf("pager %q failed, printing directly", program.String()))
		return false, nil
	}
	if waitErr != nil {
		RenderWarning(stderr, fmt.Sprintf("pager %q failed, printing directly", program.String()))
		//nolint:nilerr // pager failure intentionally falls back to writing directly to stdout
		return false, nil
	}
	return true, nil
}

func isBrokenPipeError(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed)
}

const (
	exitCodeError   = 1
	exitCodeTimeout = 8
)

// ExitCode maps a CLI execution error to its process exit status.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, backend.ErrStreamTimeout) {
		return exitCodeTimeout
	}
	return exitCodeError
}

// RenderError writes a concise error heading followed by the actionable error.
// Piped output and NO_COLOR terminals stay free of ANSI escape sequences.
func RenderError(writer io.Writer, err error) {
	theme := ThemeFor(writer)
	if !theme.Caps.ColorEnabled {
		_, _ = fmt.Fprintf(writer, "Error: %s\n", err)
		return
	}

	_ = WriteStyledWithCaps(writer, theme.Caps, fmt.Sprintf("%s %s\n", theme.error.Render("✗ Error:"), err))
}

type CwdTargetResolver interface {
	TargetFromCWD(context.Context) (backend.Target, error)
}

type ticketTargetResolver interface {
	ResolveTicketRef(context.Context, string, string, backend.TicketKind) (backend.Target, string, error)
}

// ResolveTicketFlag resolves an issue or pull request reference (record key,
// Tangled web URL, or AT URI) together with an optional --repo flag.
func ResolveTicketFlag(ctx context.Context, repoFlag, rawArg string, kind backend.TicketKind, service CwdTargetResolver) (backend.Target, string, error) {
	if resolver, ok := service.(ticketTargetResolver); ok {
		return resolver.ResolveTicketRef(ctx, repoFlag, rawArg, kind)
	}
	return backend.ResolveTicketRefOffline(ctx, repoFlag, rawArg, kind, service.TargetFromCWD)
}

// ResolveOptionalPullTarget resolves a pull request target and record key when
// an explicit reference (record key, URL, or AT URI) was given, or just the
// target repository when rawArg is empty for current-branch inference.
func ResolveOptionalPullTarget(ctx context.Context, repoFlag, rawArg string, service CwdTargetResolver) (backend.Target, string, error) {
	if rawArg == "" {
		target, err := ResolveTargetFlag(ctx, repoFlag, service)
		return target, "", err
	}
	return ResolveTicketFlag(ctx, repoFlag, rawArg, backend.TicketKindPull, service)
}

// Getwd returns the current working directory, wrapping the common error.
func Getwd() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get current directory: %w", err)
	}
	return dir, nil
}

// ResolveTarget returns the target from an explicit "handle/repo" argument
// (when args has one element) or by detecting the git remote in the CWD.
func ResolveTarget(ctx context.Context, args []string, service CwdTargetResolver) (backend.Target, error) {
	if len(args) == 1 {
		return backend.ParseTarget(args[0])
	}
	return service.TargetFromCWD(ctx)
}

// ResolveTargetFlag returns the target from a --repo flag value, or by
// detecting the git remote in the CWD when the flag is unset.
func ResolveTargetFlag(ctx context.Context, repoFlag string, service CwdTargetResolver) (backend.Target, error) {
	if repoFlag != "" {
		return backend.ParseTarget(repoFlag)
	}
	return service.TargetFromCWD(ctx)
}

type accountHandleResolver interface {
	HandleOrSelf(context.Context, string) (string, error)
}

// ResolveHandleOrSelf returns the handle from an explicit argument, or the
// authenticated user's handle. It does not fall back to CWD git detection.
func ResolveHandleOrSelf(ctx context.Context, args []string, service accountHandleResolver) (string, error) {
	if len(args) == 1 {
		return strings.TrimPrefix(args[0], "@"), nil
	}
	return service.HandleOrSelf(ctx, "")
}

// ResolveCloneTarget accepts either a complete handle/repo target or a repo
// name owned by the authenticated user.
func ResolveCloneTarget(ctx context.Context, arg string, service accountHandleResolver) (backend.Target, error) {
	if strings.Contains(arg, "/") {
		return backend.ParseTarget(arg)
	}
	if arg == "" {
		return backend.Target{}, fmt.Errorf("expected repo or handle/repo, got %q", arg)
	}

	handle, err := service.HandleOrSelf(ctx, "")
	if err != nil {
		return backend.Target{}, err
	}
	return backend.Target{Handle: handle, Repo: arg}, nil
}

func CommandBody(body, bodyFile string) (string, error) {
	if bodyFile == "" {
		return body, nil
	}
	if body != "" {
		return "", errors.New("--body and --body-file cannot be used together")
	}
	//nolint:gosec // reads user-specified --body-file path
	data, err := os.ReadFile(bodyFile)
	if err != nil {
		return "", fmt.Errorf("read body file: %w", err)
	}
	return string(data), nil
}

func BodyImageDir(bodyFile string) string {
	if bodyFile == "" {
		return ""
	}
	return filepath.Dir(bodyFile)
}

const (
	handleCompletionTimeout = 2 * time.Second
	handleCompletionLimit   = 20
)

type HandleSearcher interface {
	SearchActors(ctx context.Context, prefix string, limit int) (*backend.ActorSearchResult, error)
}

func CompleteHandleArgAt(service *app.Service, index int) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	var searcher HandleSearcher
	if service != nil {
		searcher = service
	}
	return completeHandleArgWith(searcher, index)
}

func completeHandleArgWith(searcher HandleSearcher, index int) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) != index {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return completeHandles(cmd, searcher, toComplete)
	}
}

func CompleteHandleFlag(service *app.Service) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	var searcher HandleSearcher
	if service != nil {
		searcher = service
	}
	return completeHandleFlagWith(searcher)
}

func completeHandleFlagWith(searcher HandleSearcher) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return completeHandles(cmd, searcher, toComplete)
	}
}

func CompleteAssigneeFlagWith(searcher HandleSearcher) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	searcher = nonNilHandleSearcher(searcher)
	return func(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return CompleteAssignees(cmd, searcher, toComplete)
	}
}

func nonNilHandleSearcher(searcher HandleSearcher) HandleSearcher {
	if s, ok := searcher.(*app.Service); ok && s == nil {
		return nil
	}
	return searcher
}

func CompleteAssignees(cmd *cobra.Command, searcher HandleSearcher, toComplete string) ([]string, cobra.ShellCompDirective) {
	searcher = nonNilHandleSearcher(searcher)
	trimmed := strings.TrimSpace(toComplete)
	var completions []string
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(trimmed, "@") && (lower == "" || lower == "m" || lower == "me") {
		completions = append(completions, "me")
	}
	handles, directive := completeHandles(cmd, searcher, toComplete)
	completions = append(completions, handles...)
	return completions, directive
}

func completeHandles(cmd *cobra.Command, searcher HandleSearcher, toComplete string) ([]string, cobra.ShellCompDirective) {
	if searcher == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	trimmed := strings.TrimSpace(toComplete)
	hasAt := strings.HasPrefix(trimmed, "@")
	prefix := strings.TrimPrefix(trimmed, "@")
	if prefix == "" || strings.HasPrefix(prefix, "did:") || strings.Contains(prefix, "/") {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	parentCtx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		parentCtx = cmd.Context()
	}
	ctx, cancel := context.WithTimeout(parentCtx, handleCompletionTimeout)
	defer cancel()

	result, err := searcher.SearchActors(ctx, prefix, handleCompletionLimit)
	if err != nil || result == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	seen := make(map[string]bool, len(result.Actors))
	completions := make([]string, 0, len(result.Actors))
	for _, actor := range result.Actors {
		handle := sanitizeCompletionHandle(actor.Handle)
		if handle == "" || seen[handle] {
			continue
		}
		seen[handle] = true
		if hasAt {
			completions = append(completions, "@"+handle)
		} else {
			completions = append(completions, handle)
		}
	}
	return completions, cobra.ShellCompDirectiveNoFileComp
}

func sanitizeCompletionHandle(raw string) string {
	h, err := syntax.ParseHandle(strings.TrimSpace(raw))
	if err != nil || h.IsInvalidHandle() {
		return ""
	}
	return h.String()
}
