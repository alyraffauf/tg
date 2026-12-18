package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"

	"github.com/alyraffauf/tg"
	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/spindle"
	"github.com/alyraffauf/tg/tangled"
)

func TestNewWithOptionsConfiguresRequestTimeout(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{name: "default when unset", in: 0, want: DefaultRequestTimeout},
		{name: "custom timeout", in: 2 * time.Minute, want: 2 * time.Minute},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := new(Client)
			service.Init("https://api.example", Options{
				Stdout:         io.Discard,
				Stderr:         io.Discard,
				RequestTimeout: tt.in,
			})
			if service.HTTPClient.Timeout != tt.want {
				t.Errorf("httpClient.Timeout = %v, want %v", service.HTTPClient.Timeout, tt.want)
			}
			if service.RequestTimeout() != tt.want {
				t.Errorf("requestTimeout() = %v, want %v", service.RequestTimeout(), tt.want)
			}
			appview, ok := service.Appview.(*tangled.Tangled)
			if !ok {
				t.Fatalf("appview = %T, want *tangled.Tangled", service.Appview)
			}
			if appview.Client.Client.Timeout != tt.want {
				t.Errorf("appview HTTP timeout = %v, want %v", appview.Client.Client.Timeout, tt.want)
			}
			resolver, ok := service.Resolver.(*atproto.Resolver)
			if !ok {
				t.Fatalf("resolver = %T, want *atproto.Resolver", service.Resolver)
			}
			if resolver.Timeout != tt.want {
				t.Errorf("resolver.Timeout = %v, want %v", resolver.Timeout, tt.want)
			}
			cdir, ok := resolver.Directory.(*identity.CacheDirectory)
			if !ok {
				t.Fatalf("resolver.Directory = %T, want *identity.CacheDirectory", resolver.Directory)
			}
			bdir, ok := cdir.Inner.(*identity.BaseDirectory)
			if !ok {
				t.Fatalf("CacheDirectory.Inner = %T, want *identity.BaseDirectory", cdir.Inner)
			}
			if bdir.HTTPClient.Timeout != tt.want {
				t.Errorf("resolver directory HTTPClient.Timeout = %v, want %v", bdir.HTTPClient.Timeout, tt.want)
			}
		})
	}
}

func TestRecordNotFoundResponses(t *testing.T) {
	for _, tc := range []struct {
		status  int
		name    string
		missing bool
	}{
		{400, "RecordNotFound", true},
		{404, "RecordNotFound", true},
		{404, "NotFound", true},
		{400, "NotFound", false},
		{401, "RecordNotFound", false},
		{500, "RecordNotFound", false},
		{400, "InvalidRequest", false},
	} {
		t.Run(fmt.Sprintf("%d/%s", tc.status, tc.name), func(t *testing.T) {
			err := fmt.Errorf("fetch: %w", &atclient.APIError{StatusCode: tc.status, Name: tc.name})
			if got := IsRecordNotFound(err); got != tc.missing {
				t.Fatalf("isRecordNotFound() = %v, want %v", got, tc.missing)
			}
		})
	}
}

func TestValidateWritePolicyBounds(t *testing.T) {
	valid := DefaultWritePolicy()
	if err := ValidateWritePolicy(valid); err != nil {
		t.Fatalf("DefaultWritePolicy() invalid: %v", err)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*WritePolicy)
	}{
		{"zero retries", func(p *WritePolicy) { p.Attempts = 0 }},
		{"negative retries", func(p *WritePolicy) { p.Attempts = -1 }},
		{"excessive retries", func(p *WritePolicy) { p.Attempts = MaxWriteAttempts + 1 }},
		{"unknown backoff", func(p *WritePolicy) { p.Backoff = "linear" }},
		{"negative retry delay", func(p *WritePolicy) { p.RetryDelay = -time.Millisecond }},
		{"excessive retry delay", func(p *WritePolicy) { p.RetryDelay = MaxWriteRetryDelay + time.Millisecond }},
		{"negative max backoff", func(p *WritePolicy) { p.MaxBackoff = -time.Second }},
		{"negative max wait", func(p *WritePolicy) { p.MaxWait = -time.Second }},
		{"unknown on-attest-failure", func(p *WritePolicy) { p.OnAttestFailure = "ignore" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := DefaultWritePolicy()
			tc.mutate(&policy)
			if err := ValidateWritePolicy(policy); err == nil {
				t.Fatalf("ValidateWritePolicy(%+v) = nil, want error", policy)
			}
		})
	}
}

func TestWriteBackoffSchedules(t *testing.T) {
	service := &Client{
		writeRandFloat: func() float64 { return 1.0 }, // upper edge of [delay/2, delay]
	}

	nonePolicy := WritePolicy{Attempts: 4, Backoff: BackoffNone, RetryDelay: 250 * time.Millisecond, MaxBackoff: 8 * time.Second, MaxWait: 30 * time.Second, OnAttestFailure: OnAttestFailureDefer}
	if got := service.computedBackoff(nonePolicy, 0); got != 0 {
		t.Fatalf("none backoff = %v, want 0", got)
	}

	constPolicy := nonePolicy
	constPolicy.Backoff = BackoffConstant
	for i := range 3 {
		if got := service.computedBackoff(constPolicy, i); got != 250*time.Millisecond {
			t.Fatalf("constant backoff[%d] = %v, want 250ms", i, got)
		}
	}

	expPolicy := nonePolicy
	expPolicy.Backoff = BackoffExponential
	expPolicy.MaxBackoff = time.Second
	wantFull := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, time.Second}
	for i, want := range wantFull {
		if got := service.computedBackoff(expPolicy, i); got != want {
			t.Fatalf("exponential backoff[%d] (jitter=1.0) = %v, want %v", i, got, want)
		}
	}

	service.writeRandFloat = func() float64 { return 0.0 } // lower edge of [delay/2, delay]
	wantHalf := []time.Duration{125 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, 500 * time.Millisecond}
	for i, want := range wantHalf {
		if got := service.computedBackoff(expPolicy, i); got != want {
			t.Fatalf("exponential backoff[%d] (jitter=0.0) = %v, want %v", i, got, want)
		}
	}
}

func TestExtractDID(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want string
	}{
		{name: "record uri", uri: "at://did:plc:abc123/sh.tangled.repo.issue/3kdui", want: "did:plc:abc123"},
		{name: "bare did", uri: "did:plc:abc123", want: "did:plc:abc123"},
		{name: "trailing slash", uri: "at://did:plc:abc123/", want: "did:plc:abc123"},
		{name: "empty", uri: "", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtractDID(tt.uri); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractRKey(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want string
	}{
		{name: "record uri", uri: "at://did:plc:abc123/sh.tangled.repo.issue/3kdui", want: "3kdui"},
		{name: "bare rkey", uri: "3kdui", want: "3kdui"},
		{name: "trailing slash", uri: "at://did:plc:abc123/", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtractRKey(tt.uri); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReadLabelsAcceptsKeyOnlyTokensAndIgnoresUnknownTypes(t *testing.T) {
	keys := AppliedLabelKeys([]tangled.LabelToken{
		{Key: "bug"},
		{Type: "org.example.unknown", Key: "docs"},
	})
	if !reflect.DeepEqual(keys, []string{"bug"}) {
		t.Fatalf("keys=%v", keys)
	}
}

func TestValidateSecretKey(t *testing.T) {
	t.Parallel()
	valid := []string{"A", "_", "DEPLOY_TOKEN", "_private_123", strings.Repeat("a", MaxSecretKeyBytes)}
	for _, key := range valid {
		if err := ValidateSecretKey(key); err != nil {
			t.Errorf("ValidateSecretKey(%q) error = %v", key, err)
		}
	}
	invalid := []string{
		"",
		"1starts_with_digit",
		"has-dash",
		"has space",
		"dotted.key",
		"not_a_key!",
		"ünicode",
		strings.Repeat("a", MaxSecretKeyBytes+1),
	}
	for _, key := range invalid {
		if err := ValidateSecretKey(key); err == nil {
			t.Errorf("ValidateSecretKey(%q) = nil, want error", key)
		}
	}
}

func TestValidateSecretValue(t *testing.T) {
	t.Parallel()
	if err := ValidateSecretValue("token"); err != nil {
		t.Fatalf("ValidateSecretValue(valid) error = %v", err)
	}
	if err := ValidateSecretValue(strings.Repeat("x", MaxSecretValueBytes)); err != nil {
		t.Fatalf("ValidateSecretValue(max) error = %v", err)
	}
	for _, tc := range []struct {
		name  string
		value string
	}{
		{"empty", ""},
		{"invalid utf8", string([]byte{0xff, 0xfe, 'a'})},
		{"too long", strings.Repeat("x", MaxSecretValueBytes+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateSecretValue(tc.value)
			if err == nil {
				t.Fatalf("ValidateSecretValue(%s) = nil, want error", tc.name)
			}
			if tc.value != "" && strings.Contains(err.Error(), tc.value) {
				t.Fatalf("ValidateSecretValue(%s) leaked value in error %q", tc.name, err.Error())
			}
		})
	}
}

func TestPipelineHasFailures(t *testing.T) {
	tests := []struct {
		name      string
		workflows []PipelineWorkflow
		want      bool
	}{
		{name: "success", workflows: []PipelineWorkflow{{Status: "success"}}, want: false},
		{name: "running", workflows: []PipelineWorkflow{{Status: "running"}}, want: false},
		{name: "failed", workflows: []PipelineWorkflow{{Status: "failed"}}, want: true},
		{name: "timeout", workflows: []PipelineWorkflow{{Status: "timeout"}}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pipelineHasFailures(Pipeline{Workflows: test.workflows}); got != test.want {
				t.Fatalf("pipelineHasFailures() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestSelectCancellableWorkflows(t *testing.T) {
	workflows := []spindle.Workflow{
		{Name: "pending.yml", Status: "pending"},
		{Name: "running.yml", Status: "running"},
		{Name: "done.yml", Status: "success"},
	}
	if got := selectCancellableWorkflows(workflows, nil); !slices.Equal(got, []string{"pending.yml", "running.yml"}) {
		t.Fatalf("all cancellable workflows = %q", got)
	}
	if got := selectCancellableWorkflows(workflows, []string{"running.yml", "done.yml"}); !slices.Equal(got, []string{"running.yml"}) {
		t.Fatalf("selected cancellable workflows = %q", got)
	}
}

func TestParsePipelineTriggerInputs(t *testing.T) {
	parsed, err := ParsePipelineTriggerInputs([]string{
		"ENVIRONMENT=staging",
		"EMPTY=",
		"EXPR=a=b=c",
		"TAGS=alpha,beta",
		"ENVIRONMENT=production",
	})
	if err != nil {
		t.Fatalf("ParsePipelineTriggerInputs() error = %v", err)
	}
	want := []PipelineTriggerInput{
		{Key: "ENVIRONMENT", Value: "staging"},
		{Key: "EMPTY", Value: ""},
		{Key: "EXPR", Value: "a=b=c"},
		{Key: "TAGS", Value: "alpha,beta"},
		{Key: "ENVIRONMENT", Value: "production"},
	}
	if !slices.Equal(parsed, want) {
		t.Fatalf("parsed = %+v, want %+v", parsed, want)
	}

	for _, bad := range []string{
		"NOEQUALS",
		"=supersecret",
		"   =supersecret",
		"BAD KEY=supersecret",
		"A\u00a0B=supersecret",
		"KEY\t=supersecret",
		"KEY=bad\x00supersecret",
	} {
		_, err := ParsePipelineTriggerInput(bad)
		if err == nil {
			t.Errorf("ParsePipelineTriggerInput(%q) succeeded, want error", bad)
			continue
		}
		if strings.Contains(err.Error(), "supersecret") {
			t.Errorf("ParsePipelineTriggerInput(%q) leaked value in error: %v", bad, err)
		}
	}
}

func TestBlockedWorkflowsCanBeCancelled(t *testing.T) {
	workflows := []spindle.Workflow{{Name: "build.yml", Status: "blocked"}, {Name: "done.yml", Status: "success"}}
	if err := validateSelectedWorkflows(workflows, []string{"build.yml"}); err != nil {
		t.Fatal(err)
	}
	if got := selectCancellableWorkflows(workflows, nil); !slices.Equal(got, []string{"build.yml"}) {
		t.Fatalf("cancellable=%v", got)
	}
}

func TestPipelineSucceeded(t *testing.T) {
	tests := []struct {
		name      string
		workflows []PipelineWorkflow
		want      bool
	}{
		{name: "empty", workflows: nil, want: false},
		{name: "single success", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "success"}}, want: true},
		{name: "multiple success", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "success"}, {ID: "test.yml", Status: "success"}}, want: true},
		{name: "running", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "running"}}, want: false},
		{name: "pending", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "pending"}}, want: false},
		{name: "blocked", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "blocked"}}, want: false},
		{name: "cancelled", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "cancelled"}}, want: false},
		{name: "failed", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "failed"}}, want: false},
		{name: "timeout", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "timeout"}}, want: false},
		{name: "mixed success and cancelled", workflows: []PipelineWorkflow{{ID: "build.yml", Status: "success"}, {ID: "test.yml", Status: "cancelled"}}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pipelineSucceeded(test.workflows); got != test.want {
				t.Fatalf("pipelineSucceeded() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestPipelineWorkflowsSucceeded(t *testing.T) {
	workflows := []PipelineWorkflow{
		{ID: "build.yml", Name: "Build", Status: "success"},
		{ID: "lint.yml", Name: "build.yml", Status: "failed"},
		{ID: "id-only.yml", Name: "", Status: "success"},
		{ID: "cancel.yml", Name: "cancel.yml", Status: "cancelled"},
	}
	tests := []struct {
		name     string
		selected []string
		want     bool
	}{
		{name: "all workflows with failure", selected: nil, want: false},
		{name: "selected by Name matches Spindle subscription semantics over ID collision", selected: []string{"build.yml"}, want: false},
		{name: "selected by Name succeeds", selected: []string{"Build"}, want: true},
		{name: "selected by ID fallback when Name empty", selected: []string{"id-only.yml"}, want: true},
		{name: "selected failed workflow by ID", selected: []string{"lint.yml"}, want: false},
		{name: "selected cancelled workflow", selected: []string{"cancel.yml"}, want: false},
		{name: "mixed selected workflows", selected: []string{"Build", "cancel.yml"}, want: false},
		{name: "unknown workflow", selected: []string{"missing.yml"}, want: false},
		{name: "empty selector", selected: []string{""}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pipelineWorkflowsSucceeded(workflows, test.selected); got != test.want {
				t.Fatalf("pipelineWorkflowsSucceeded(%v) = %t, want %t", test.selected, got, test.want)
			}
		})
	}
}

func TestSelectFailedWorkflows(t *testing.T) {
	workflows := []spindle.Workflow{
		{ID: "ci.yml", Name: "CI", Status: "failed"},
		{ID: "lint.yml", Name: "", Status: "timeout"},
		{ID: "deploy.yml", Name: "Deploy", Status: "cancelled"},
		{ID: "ci.yml", Name: "CI duplicate", Status: "failed"},
		{ID: "ok.yml", Name: "ok.yml", Status: "success"},
		{ID: "run.yml", Name: "run.yml", Status: "running"},
		{ID: "wait.yml", Name: "wait.yml", Status: "pending"},
		{ID: "gate.yml", Name: "gate.yml", Status: "blocked"},
	}
	got, err := selectFailedWorkflows(workflows)
	if err != nil {
		t.Fatalf("selectFailedWorkflows() error = %v", err)
	}
	want := []string{"ci.yml", "lint.yml", "deploy.yml"}
	if !slices.Equal(got, want) {
		t.Fatalf("selectFailedWorkflows() = %q, want %q", got, want)
	}
}

func TestSelectFailedWorkflowsRejectsMissingID(t *testing.T) {
	_, err := selectFailedWorkflows([]spindle.Workflow{
		{ID: "ok.yml", Name: "ok.yml", Status: "success"},
		{ID: "", Name: "ok.yml", Status: "failed"},
	})
	if err == nil || !strings.Contains(err.Error(), "no ID") {
		t.Fatalf("selectFailedWorkflows() error = %v, want missing ID error", err)
	}
}

func TestAuthDir(t *testing.T) {
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)

	service := &Client{}
	wantDir := filepath.Join(dataHome, "tg")
	wantCreds := filepath.Join(wantDir, "credentials.json")

	got, err := service.AuthDir()
	if err != nil {
		t.Fatalf("AuthDir() error = %v", err)
	}
	if got.Path != wantDir {
		t.Fatalf("Path = %q, want %q", got.Path, wantDir)
	}
	if got.CredentialsFile != wantCreds {
		t.Fatalf("CredentialsFile = %q, want %q", got.CredentialsFile, wantCreds)
	}
	if got.DefaultStorage != "keyring" {
		t.Fatalf("DefaultStorage = %q, want %q", got.DefaultStorage, "keyring")
	}
	if got.Exists {
		t.Fatalf("Exists = true before directory creation, want false")
	}
	if _, statErr := os.Stat(wantDir); !os.IsNotExist(statErr) {
		t.Fatalf("AuthDir() created directory unexpectedly: stat err = %v", statErr)
	}

	if err = os.MkdirAll(wantDir, 0o700); err != nil {
		t.Fatalf("create dir: %v", err)
	}
	got, err = service.AuthDir()
	if err != nil {
		t.Fatalf("AuthDir() after mkdir error = %v", err)
	}
	if !got.Exists {
		t.Fatalf("Exists = false after directory creation, want true")
	}
}

func TestSkillShowMatchesEmbeddedRepoSkill(t *testing.T) {
	t.Parallel()

	onDisk, err := os.ReadFile(filepath.Join("..", "..", "..", "SKILL.md"))
	if err != nil {
		t.Fatalf("read repo SKILL.md: %v", err)
	}

	service := &Client{}
	result := service.SkillShow("0.12.0")
	if result.Name != "tg" {
		t.Fatalf("Name = %q, want %q", result.Name, "tg")
	}
	if result.Version != "0.12.0" {
		t.Fatalf("Version = %q, want %q", result.Version, "0.12.0")
	}
	if result.Content != string(onDisk) {
		t.Fatal("SkillShow content does not match repo SKILL.md")
	}
	if !strings.HasPrefix(result.Content, "---\nname: tg\ndescription:") {
		t.Fatalf("SkillShow content missing expected frontmatter: %q", result.Content[:min(len(result.Content), 80)])
	}
}

func TestSkillPathUsesXDGDataHomeAndRefreshesStaleContent(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)

	service := &Client{}
	wantPath := filepath.Join(xdg, "tg", "skills", "tg", "SKILL.md")

	if err := os.MkdirAll(filepath.Dir(wantPath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(wantPath, []byte("stale skill from older version\n"), 0o600); err != nil {
		t.Fatalf("seed stale skill: %v", err)
	}

	result, err := service.SkillPath("0.12.0")
	if err != nil {
		t.Fatalf("SkillPath() error = %v", err)
	}
	if result.Name != "tg" || result.Version != "0.12.0" {
		t.Fatalf("SkillPath() metadata = %+v", result)
	}
	if result.Path != wantPath {
		t.Fatalf("Path = %q, want %q", result.Path, wantPath)
	}

	got, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read written skill: %v", err)
	}
	if string(got) != tg.SkillMarkdown {
		t.Fatal("written skill file does not match embedded SKILL.md")
	}

	info, err := os.Stat(result.Path)
	if err != nil {
		t.Fatalf("stat written skill: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
	}

	entries, err := os.ReadDir(filepath.Dir(result.Path))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "SKILL.md" {
		t.Fatalf("unexpected directory entries: %+v", entries)
	}
}

func TestSkillPathIgnoresRelativeXDGDataHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", "relative/data")

	service := &Client{}
	result, err := service.SkillPath("0.12.0")
	if err != nil {
		t.Fatalf("SkillPath() error = %v", err)
	}
	wantPath := filepath.Join(home, ".local", "share", "tg", "skills", "tg", "SKILL.md")
	if result.Path != wantPath {
		t.Fatalf("Path = %q, want %q", result.Path, wantPath)
	}
	if !filepath.IsAbs(result.Path) {
		t.Fatalf("Path = %q is not absolute", result.Path)
	}
}

func TestSkillPathRejectsRelativeHomeDirectory(t *testing.T) {
	t.Setenv("HOME", "relative/home")
	t.Setenv("USERPROFILE", "relative/home")
	t.Setenv("XDG_DATA_HOME", "")

	service := &Client{}
	if _, err := service.SkillPath("0.12.0"); err == nil || !strings.Contains(err.Error(), "not an absolute path") {
		t.Fatalf("SkillPath() error = %v, want non-absolute home error", err)
	}
}

func TestSkillPathReplacesSymlinkWithoutModifyingTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires Unix symlink permissions")
	}
	t.Parallel()

	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("untouched\n"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	skillPath := filepath.Join(dir, "SKILL.md")
	if err := os.Symlink(outside, skillPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	service := &Client{skillDirectory: dir}
	result, err := service.SkillPath("0.12.0")
	if err != nil {
		t.Fatalf("SkillPath() error = %v", err)
	}
	if result.Path != skillPath {
		t.Fatalf("Path = %q, want %q", result.Path, skillPath)
	}

	outsideData, err := os.ReadFile(outside) //nolint:gosec // reads temp file created in this test
	if err != nil {
		t.Fatalf("read outside file: %v", err)
	}
	if string(outsideData) != "untouched\n" {
		t.Fatalf("outside symlink target was modified: %q", string(outsideData))
	}

	linkInfo, err := os.Lstat(skillPath)
	if err != nil {
		t.Fatalf("lstat skill file: %v", err)
	}
	if linkInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatal("SKILL.md remained a symlink instead of being replaced with a regular file")
	}
}

func TestSkillPathReturnsErrorWhenDestinationIsDirectory(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "SKILL.md"), 0o700); err != nil {
		t.Fatalf("mkdir conflicting dir: %v", err)
	}

	service := &Client{skillDirectory: dir}
	if _, err := service.SkillPath("0.12.0"); err == nil {
		t.Fatal("SkillPath() succeeded when SKILL.md is a directory")
	}
}

func TestSkillPathConcurrentWrites(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	service := &Client{skillDirectory: dir}

	const workers = 8
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			res, err := service.SkillPath("0.12.0")
			if err != nil {
				errs <- err
				return
			}
			got, err := os.ReadFile(res.Path)
			if err != nil {
				errs <- err
				return
			}
			if string(got) != tg.SkillMarkdown {
				errs <- os.ErrInvalid
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SkillPath() error = %v", err)
	}
}

type declareRepoTestPDS struct {
	PDSClient

	tokens []string
}

func (p *declareRepoTestPDS) GetServiceAuth(_ context.Context, audience, method string) (string, error) {
	if method != "org.tangled.ci.declareRepo" {
		return "", fmt.Errorf("unexpected service auth method %q", method)
	}
	token := fmt.Sprintf("tok-%d-%s", len(p.tokens)+1, audience)
	p.tokens = append(p.tokens, token)
	return token, nil
}

type declareRepoTestSpindle struct {
	PipelineClient

	tokens []string
	errs   []error
	calls  int
}

func (f *declareRepoTestSpindle) New(string) (PipelineClient, error) { return f, nil }

func (f *declareRepoTestSpindle) NewPublicOnly(string) (PipelineClient, error) { return f, nil }

func (f *declareRepoTestSpindle) NewWithToken(_, token string) (PipelineClient, error) {
	f.tokens = append(f.tokens, token)
	return f, nil
}

func (f *declareRepoTestSpindle) DeclareRepo(_ context.Context, _ string) error {
	idx := f.calls
	f.calls++
	if idx < len(f.errs) {
		return f.errs[idx]
	}
	return nil
}

func TestDeclarePrivateRepoOnSpindleRetriesTransientNotReady(t *testing.T) {
	tests := []struct {
		name       string
		errs       []error
		wantErr    bool
		wantCalls  int
		wantSleeps []time.Duration
	}{
		{
			name:      "succeeds on first attempt",
			errs:      []error{nil},
			wantCalls: 1,
		},
		{
			name: "retries 404 then 503 and succeeds on third attempt",
			errs: []error{
				&atclient.APIError{StatusCode: http.StatusNotFound, Name: "RepoNotFound"},
				&atclient.APIError{StatusCode: http.StatusServiceUnavailable, Name: "Unavailable"},
				nil,
			},
			wantCalls:  3,
			wantSleeps: []time.Duration{2 * time.Second, 5 * time.Second},
		},
		{
			name:       "returns final error after exhausting retries",
			errs:       []error{&atclient.APIError{StatusCode: http.StatusNotFound}, &atclient.APIError{StatusCode: http.StatusNotFound}, &atclient.APIError{StatusCode: http.StatusServiceUnavailable}},
			wantErr:    true,
			wantCalls:  3,
			wantSleeps: []time.Duration{2 * time.Second, 5 * time.Second},
		},
		{
			name:      "does not retry non-transient client errors",
			errs:      []error{&atclient.APIError{StatusCode: http.StatusForbidden, Name: "Forbidden"}},
			wantErr:   true,
			wantCalls: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pds := &declareRepoTestPDS{}
			spindleFake := &declareRepoTestSpindle{errs: tc.errs}
			var sleeps []time.Duration
			client := &Client{
				Spindle: spindleFake,
				WriteSleep: func(_ context.Context, d time.Duration) error {
					sleeps = append(sleeps, d)
					return nil
				},
			}

			err := client.DeclarePrivateRepoOnSpindle(context.Background(), pds, "spindle.example", "did:plc:repo")
			if (err != nil) != tc.wantErr {
				t.Fatalf("DeclarePrivateRepoOnSpindle() error = %v, wantErr = %v", err, tc.wantErr)
			}
			if spindleFake.calls != tc.wantCalls {
				t.Fatalf("DeclareRepo calls = %d, want %d", spindleFake.calls, tc.wantCalls)
			}
			if !slices.Equal(sleeps, tc.wantSleeps) {
				t.Fatalf("sleeps = %v, want %v", sleeps, tc.wantSleeps)
			}
			if len(pds.tokens) != tc.wantCalls || !slices.Equal(spindleFake.tokens, pds.tokens) {
				t.Fatalf("expected fresh service-auth token per attempt: minted=%v used=%v", pds.tokens, spindleFake.tokens)
			}
		})
	}
}

func TestDeclarePrivateRepoOnSpindleHonorsContextCancelDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pds := &declareRepoTestPDS{}
	spindleFake := &declareRepoTestSpindle{
		errs: []error{&atclient.APIError{StatusCode: http.StatusNotFound}},
	}
	client := &Client{
		Spindle: spindleFake,
		WriteSleep: func(c context.Context, _ time.Duration) error {
			cancel()
			return c.Err()
		},
	}

	err := client.DeclarePrivateRepoOnSpindle(ctx, pds, "spindle.example", "did:plc:repo")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DeclarePrivateRepoOnSpindle() error = %v, want context.Canceled", err)
	}
	if spindleFake.calls != 1 {
		t.Fatalf("DeclareRepo calls = %d, want 1", spindleFake.calls)
	}
}
