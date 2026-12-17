package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type testReactionService struct {
	cwdTarget    app.Target
	cwdErr       error
	cwdCalls     int
	createCalls  int
	createTarget app.Target
	createInput  app.CreateReactionInput
	createRes    *app.ReactionCreateResult
	createErr    error
	deleteCalls  int
	deleteTarget app.Target
	deleteInput  app.DeleteReactionInput
	deleteRes    *app.ReactionDeleteResult
	deleteErr    error
}

func (s *testReactionService) TargetFromCWD(context.Context) (app.Target, error) {
	s.cwdCalls++
	return s.cwdTarget, s.cwdErr
}

func (s *testReactionService) CreateReaction(_ context.Context, target app.Target, input app.CreateReactionInput) (*app.ReactionCreateResult, error) {
	s.createCalls++
	s.createTarget = target
	s.createInput = input
	return s.createRes, s.createErr
}

func (s *testReactionService) DeleteReaction(_ context.Context, target app.Target, input app.DeleteReactionInput) (*app.ReactionDeleteResult, error) {
	s.deleteCalls++
	s.deleteTarget = target
	s.deleteInput = input
	return s.deleteRes, s.deleteErr
}

func TestReactionCreateCommandOutputsAndTargetResolution(t *testing.T) {
	svc := &testReactionService{
		cwdTarget: app.Target{Handle: "alice.test", Repo: "demo"},
		createRes: &app.ReactionCreateResult{
			Rkey:     "rx1",
			URI:      "at://did:plc:repo/org.tangled.feed.reaction/rx1",
			CID:      "bafycid",
			Subject:  "at://did:plc:repo/org.tangled.track.ticket/42",
			Reaction: "🚀",
			Warnings: []string{"Bobbin pending"},
		},
	}

	// Human output + CWD detection + warning on stderr.
	var stdout, stderr bytes.Buffer
	cmd := newReactionCreateCommand(svc)
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().Bool("markdown", false, "")
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"rocket", "--on", "42"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("create execute error = %v", err)
	}
	if svc.cwdCalls != 1 || svc.createTarget != svc.cwdTarget || svc.createInput.Reaction != "rocket" || svc.createInput.Ticket != "42" {
		t.Fatalf("cwdCalls=%d target=%+v input=%+v", svc.cwdCalls, svc.createTarget, svc.createInput)
	}
	if !strings.Contains(stdout.String(), "Added reaction 🚀 (at://did:plc:repo/org.tangled.feed.reaction/rx1)") {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Bobbin pending") {
		t.Fatalf("stderr = %q", stderr.String())
	}

	// AT-URI skips CWD detection and outputs JSON.
	svc.cwdErr = errors.New("should not detect CWD")
	stdout.Reset()
	stderr.Reset()
	cmdJSON := newReactionCreateCommand(svc)
	cmdJSON.Flags().Bool("json", false, "")
	cmdJSON.Flags().Bool("markdown", false, "")
	cmdJSON.SetOut(&stdout)
	cmdJSON.SetErr(&stderr)
	cmdJSON.SetArgs([]string{"--json", "👍", "--on-comment", "at://did:plc:repo/org.tangled.feed.comment/c1"})
	if err := cmdJSON.Execute(); err != nil {
		t.Fatalf("create --json error = %v", err)
	}
	if svc.cwdCalls != 1 || svc.createTarget != (app.Target{}) || svc.createInput.Comment != "at://did:plc:repo/org.tangled.feed.comment/c1" {
		t.Fatalf("cwdCalls=%d target=%+v input=%+v", svc.cwdCalls, svc.createTarget, svc.createInput)
	}
	var decoded app.ReactionCreateResult
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("json decode error = %v\n%s", err, stdout.String())
	}
	if decoded.Rkey != "rx1" || decoded.Reaction != "🚀" {
		t.Fatalf("decoded = %+v", decoded)
	}

	// Markdown output.
	stdout.Reset()
	cmdMD := newReactionCreateCommand(svc)
	cmdMD.Flags().Bool("json", false, "")
	cmdMD.Flags().Bool("markdown", false, "")
	cmdMD.SetOut(&stdout)
	cmdMD.SetErr(&stderr)
	cmdMD.SetArgs([]string{"--markdown", "rocket", "--repo", "alice.test/demo", "--on", "42"})
	if err := cmdMD.Execute(); err != nil {
		t.Fatalf("create --markdown error = %v", err)
	}
	for _, want := range []string{"🚀", "`at://did:plc:repo/org.tangled.track.ticket/42`", "`rx1`"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("markdown missing %q:\n%s", want, stdout.String())
		}
	}
}

func TestReactionDeleteCommandAndAlias(t *testing.T) {
	svc := &testReactionService{
		cwdErr: errors.New("no git repo"),
		deleteRes: &app.ReactionDeleteResult{
			Rkey: "rx1",
			URI:  "at://did:plc:repo/org.tangled.feed.reaction/rx1",
		},
	}

	root := newReactionCommand()
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")
	root.AddCommand(newReactionCreateCommand(svc), newReactionDeleteCommand(svc))

	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"rm", "at://did:plc:repo/org.tangled.feed.reaction/rx1"})
	if err := root.Execute(); err != nil {
		t.Fatalf("rm execute error = %v", err)
	}
	if svc.cwdCalls != 0 || svc.deleteTarget != (app.Target{}) || svc.deleteInput.Reaction != "at://did:plc:repo/org.tangled.feed.reaction/rx1" {
		t.Fatalf("cwdCalls=%d target=%+v input=%+v", svc.cwdCalls, svc.deleteTarget, svc.deleteInput)
	}
	if !strings.Contains(stdout.String(), "Deleted reaction at://did:plc:repo/org.tangled.feed.reaction/rx1") {
		t.Fatalf("stdout = %q", stdout.String())
	}

	// Delete by emoji + --on with explicit --repo and --markdown.
	stdout.Reset()
	root.SetArgs([]string{"delete", "--markdown", "--repo", "alice.test/demo", "--on", "42", "rocket"})
	if err := root.Execute(); err != nil {
		t.Fatalf("delete --markdown error = %v", err)
	}
	if svc.deleteTarget != (app.Target{Handle: "alice.test", Repo: "demo"}) || svc.deleteInput.Ticket != "42" || svc.deleteInput.Reaction != "rocket" {
		t.Fatalf("target=%+v input=%+v", svc.deleteTarget, svc.deleteInput)
	}
	if !strings.Contains(stdout.String(), "`rx1`") || !strings.Contains(stdout.String(), "`at://did:plc:repo/org.tangled.feed.reaction/rx1`") {
		t.Fatalf("markdown = %q", stdout.String())
	}
}

func TestReactionFlagValidation(t *testing.T) {
	root := NewRoot(&app.Service{})
	cmd, _, err := root.Find([]string{"reaction", "create"})
	if err != nil {
		t.Fatalf("find reaction create: %v", err)
	}
	if !strings.Contains(cmd.Long, "thumbs_up") || !strings.Contains(cmd.Long, "rocket") {
		t.Fatalf("help missing reaction table:\n%s", cmd.Long)
	}

	// Missing both --on and --on-comment.
	var errOut bytes.Buffer
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&errOut)
	root.SetArgs([]string{"reaction", "create", "rocket"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected error when neither --on nor --on-comment is provided")
	}

	// Both --on and --on-comment on delete.
	root2 := NewRoot(&app.Service{})
	root2.SetOut(&bytes.Buffer{})
	root2.SetErr(&bytes.Buffer{})
	root2.SetArgs([]string{"reaction", "delete", "rocket", "--on", "42", "--on-comment", "c1"})
	if err := root2.Execute(); err == nil {
		t.Fatal("expected error when both --on and --on-comment are provided")
	}

	// Explicitly supplied blank --on / --on-comment must fail without calling DeleteReaction or CreateReaction.
	svc := &testReactionService{
		cwdTarget: app.Target{Handle: "alice.test", Repo: "demo"},
		createRes: &app.ReactionCreateResult{Rkey: "rx1", URI: "at://did:plc:repo/org.tangled.feed.reaction/rx1", Reaction: "🚀"},
		deleteRes: &app.ReactionDeleteResult{Rkey: "rx1", URI: "at://did:plc:repo/org.tangled.feed.reaction/rx1"},
	}
	for _, argv := range [][]string{
		{"delete", "rx1", "--repo", "alice.test/demo", "--on", ""},
		{"delete", "rx1", "--repo", "alice.test/demo", "--on", "   "},
		{"delete", "rx1", "--repo", "alice.test/demo", "--on-comment", ""},
		{"create", "rocket", "--repo", "alice.test/demo", "--on", ""},
		{"create", "rocket", "--repo", "alice.test/demo", "--on-comment", "   "},
	} {
		rxRoot := newReactionCommand()
		rxRoot.PersistentFlags().Bool("json", false, "")
		rxRoot.PersistentFlags().Bool("markdown", false, "")
		rxRoot.AddCommand(newReactionCreateCommand(svc), newReactionDeleteCommand(svc))
		rxRoot.SetOut(&bytes.Buffer{})
		rxRoot.SetErr(&bytes.Buffer{})
		rxRoot.SetArgs(argv)
		if err := rxRoot.Execute(); err == nil {
			t.Fatalf("args %v succeeded, want blank target error", argv)
		}
	}
	if svc.createInput != (app.CreateReactionInput{}) || svc.deleteInput != (app.DeleteReactionInput{}) {
		t.Fatalf("blank target flags dispatched mutation: create=%+v delete=%+v", svc.createInput, svc.deleteInput)
	}
}

func TestReactionPreflightDynamicTemplate(t *testing.T) {
	defaultCfg := templateConfig{Default: "default"}
	svc := &testReactionService{
		cwdErr: errors.New("should not resolve CWD before template preflight"),
		createRes: &app.ReactionCreateResult{
			Rkey:     "rx1",
			URI:      "at://did:plc:repo/org.tangled.feed.reaction/rx1",
			CID:      "bafycid",
			Subject:  "at://did:plc:repo/org.tangled.track.ticket/42",
			Reaction: "🚀",
		},
		deleteRes: &app.ReactionDeleteResult{
			Rkey: "rx1",
			URI:  "at://did:plc:repo/org.tangled.feed.reaction/rx1",
		},
	}

	if _, err := runTestSubcommand(t, newReactionCreateCommand(svc), defaultCfg, "rocket", "--repo", "alice.test/demo", "--on", "42", "-T", "typo_field"); err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("reaction create invalid -T err = %v, want unknown field error", err)
	}
	if _, err := runTestSubcommand(t, newReactionDeleteCommand(svc), defaultCfg, "rx1", "--repo", "alice.test/demo", "-T", "typo_field"); err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("reaction delete invalid -T err = %v, want unknown field error", err)
	}
	if _, err := runTestSubcommand(t, newReactionDeleteCommand(svc), defaultCfg, "rocket", "--repo", "alice.test/demo", "--on", "42", "-T", "typo_field"); err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("reaction delete by emoji invalid -T err = %v, want unknown field error", err)
	}
	if svc.cwdCalls != 0 || svc.createCalls != 0 || svc.deleteCalls != 0 {
		t.Fatalf("invalid -T dispatched service calls: cwd=%d create=%d delete=%d", svc.cwdCalls, svc.createCalls, svc.deleteCalls)
	}

	out, err := runTestSubcommand(t, newReactionCreateCommand(svc), defaultCfg, "rocket", "--repo", "alice.test/demo", "--on", "42", "-T", "reaction")
	if err != nil {
		t.Fatalf("reaction create valid -T err = %v", err)
	}
	if svc.createCalls != 1 || strings.TrimSpace(out) != "🚀" {
		t.Fatalf("createCalls=%d out=%q", svc.createCalls, out)
	}
	out, err = runTestSubcommand(t, newReactionDeleteCommand(svc), defaultCfg, "rx1", "--repo", "alice.test/demo", "-T", "rkey")
	if err != nil {
		t.Fatalf("reaction delete valid -T err = %v", err)
	}
	if svc.deleteCalls != 1 || strings.TrimSpace(out) != "rx1" {
		t.Fatalf("deleteCalls=%d out=%q", svc.deleteCalls, out)
	}
}
