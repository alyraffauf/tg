package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type fakeForkService struct {
	gotInput app.ForkRepoInput
	result   *app.RepoForkResult
}

func (f *fakeForkService) ForkRepoWithOptions(_ context.Context, in app.ForkRepoInput) (*app.RepoForkResult, error) {
	f.gotInput = in
	return f.result, nil
}

func TestRepoCreatePassesPrivateFlagAndRendersPrivateOutput(t *testing.T) {
	var got app.CreateRepoInput
	command := newRepoCreateCommand(func(_ context.Context, in app.CreateRepoInput) (*app.RepoCreateResult, error) {
		got = in
		return &app.RepoCreateResult{
			Handle: "owner.test", Name: in.Name, URI: "at://did:plc:repo/org.tangled.repo.manifest/self",
			RepoDID: "did:plc:repo", Declared: true, Private: in.Private,
		}, nil
	}, "knot.priv.example", "22", "https")
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"secret", "--private"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !got.Private {
		t.Fatalf("CreateRepoInput.Private = false, want true")
	}
	if !strings.Contains(stdout.String(), "private repository owner.test/secret") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRepoForkPassesPrivateFlagAndRendersPrivateOutput(t *testing.T) {
	svc := &fakeForkService{result: &app.RepoForkResult{
		Handle: "owner.test", Name: "secret-fork", RepoDID: "did:plc:fork",
		Declared: true, Private: true, ImportStatus: "present",
	}}
	command := newRepoForkCommand(svc)
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	command.Flags().Bool("json", false, "")
	command.SetArgs([]string{"alice.test/secret", "secret-fork", "--private"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !svc.gotInput.Private || svc.gotInput.Name != "secret-fork" {
		t.Fatalf("ForkRepoInput = %+v", svc.gotInput)
	}
	if !strings.Contains(stdout.String(), "Forked alice.test/secret as private repository owner.test/secret-fork") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRepoEditHasVisibilityFlag(t *testing.T) {
	command := newRepoEditCommand(&app.Service{})
	if command.Flags().Lookup("visibility") == nil {
		t.Fatal("repo edit missing --visibility flag")
	}
}
