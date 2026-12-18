package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/internal/app"
)

type fakeArtifactService struct {
	cwdTarget  app.Target
	cwdErr     error
	listTarget app.Target
	listOpts   app.ArtifactListOptions
	listResult *app.ArtifactListResult
	listErr    error

	uploadTarget app.Target
	uploadOpts   app.ArtifactUploadOptions
	uploadResult *app.ArtifactUploadResult
	uploadErr    error

	deleteTarget app.Target
	deleteOpts   app.ArtifactDeleteOptions
	deleteResult *app.ArtifactDeleteResult
	deleteErr    error
}

func (f *fakeArtifactService) TargetFromCWD(context.Context) (app.Target, error) {
	return f.cwdTarget, f.cwdErr
}

func (f *fakeArtifactService) ListArtifacts(_ context.Context, t app.Target, opts app.ArtifactListOptions) (*app.ArtifactListResult, error) {
	f.listTarget = t
	f.listOpts = opts
	return f.listResult, f.listErr
}

func (f *fakeArtifactService) UploadArtifacts(_ context.Context, t app.Target, opts app.ArtifactUploadOptions) (*app.ArtifactUploadResult, error) {
	f.uploadTarget = t
	f.uploadOpts = opts
	return f.uploadResult, f.uploadErr
}

func (f *fakeArtifactService) DeleteArtifact(_ context.Context, t app.Target, opts app.ArtifactDeleteOptions) (*app.ArtifactDeleteResult, error) {
	f.deleteTarget = t
	f.deleteOpts = opts
	return f.deleteResult, f.deleteErr
}

func attachTestOutputFlags(cmd *cobra.Command) {
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.Flags().Bool("json", false, "Print JSON output")
	cmd.Flags().Bool("markdown", false, "Print raw Markdown output")
}

func TestArtifactCommandRegistered(t *testing.T) {
	root := NewRoot(&app.Service{})
	for _, path := range [][]string{
		{"artifact", "list"},
		{"artifact", "ls"},
		{"artifact", "upload"},
		{"artifact", "delete"},
		{"artifact", "rm"},
	} {
		if _, _, err := root.Find(path); err != nil {
			t.Fatalf("root.Find(%v) error = %v", path, err)
		}
	}
}

func TestArtifactListCommand(t *testing.T) {
	t.Run("human, json, and markdown output with filters", func(t *testing.T) {
		fake := &fakeArtifactService{
			listResult: &app.ArtifactListResult{
				Items: []app.Artifact{
					{
						Rkey:        "3k1",
						URI:         "at://did:plc:repo/org.tangled.repo.artifact/3k1",
						Name:        "tg-v1.0.0.tar.gz",
						Commit:      "abcdef1234567890abcdef1234567890abcdef12",
						Tags:        []string{"v1.0.0"},
						BlobCID:     "bafkreitest",
						Size:        2048,
						MimeType:    "application/gzip",
						Author:      app.Author{DID: "did:plc:alice", Handle: "alice.example"},
						CreatedAt:   "2026-12-17T00:00:00Z",
						DownloadURL: "https://tangled.org/aly.gg/tg/artifacts/3k1",
					},
				},
				Warnings: []app.RecordWarning{{Error: "tag warning"}},
			},
		}

		// Human output with positional repo
		cmd := newArtifactListCommand(fake)
		attachTestOutputFlags(cmd)
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"aly.gg/tg", "--tag", "v1.0.0", "-L", "10", "--order", "oldest"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if fake.listTarget.Handle != "aly.gg" || fake.listTarget.Repo != "tg" {
			t.Fatalf("target = %+v", fake.listTarget)
		}
		if fake.listOpts.Tag != "v1.0.0" || fake.listOpts.Limit != 10 || fake.listOpts.Order != "oldest" {
			t.Fatalf("opts = %+v", fake.listOpts)
		}
		if !strings.Contains(out.String(), "tg-v1.0.0.tar.gz") || !strings.Contains(out.String(), "2.0 KB") {
			t.Fatalf("human output = %q", out.String())
		}
		if !strings.Contains(errBuf.String(), "tag warning") {
			t.Fatalf("stderr = %q", errBuf.String())
		}

		// JSON output with --repo flag
		cmdJSON := newArtifactListCommand(fake)
		attachTestOutputFlags(cmdJSON)
		out.Reset()
		cmdJSON.SetOut(&out)
		cmdJSON.SetArgs([]string{"--repo", "aly.gg/tg", "--json"})
		if err := cmdJSON.Execute(); err != nil {
			t.Fatalf("Execute(--json) error = %v", err)
		}
		var decoded app.ArtifactListResult
		if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal error = %v (output=%q)", err, out.String())
		}
		if len(decoded.Items) != 1 || decoded.Items[0].Name != "tg-v1.0.0.tar.gz" {
			t.Fatalf("decoded = %+v", decoded)
		}

		// Markdown output
		cmdMD := newArtifactListCommand(fake)
		attachTestOutputFlags(cmdMD)
		out.Reset()
		cmdMD.SetOut(&out)
		cmdMD.SetArgs([]string{"aly.gg/tg", "--markdown"})
		if err := cmdMD.Execute(); err != nil {
			t.Fatalf("Execute(--markdown) error = %v", err)
		}
		if !strings.Contains(out.String(), "| ID | Name | Tag | Commit | Size | Author | Created |") {
			t.Fatalf("markdown output = %q", out.String())
		}
	})

	t.Run("rejects conflicting positional repo and --repo or invalid limit", func(t *testing.T) {
		fake := &fakeArtifactService{}
		cmd := newArtifactListCommand(fake)
		attachTestOutputFlags(cmd)
		cmd.SetArgs([]string{"aly.gg/tg", "--repo", "aly.gg/tg"})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "cannot specify both") {
			t.Fatalf("expected conflict error, got %v", err)
		}

		cmdZero := newArtifactListCommand(fake)
		attachTestOutputFlags(cmdZero)
		cmdZero.SetArgs([]string{"aly.gg/tg", "--limit", "0"})
		if err := cmdZero.Execute(); err == nil || !strings.Contains(err.Error(), "between 1 and 1000") {
			t.Fatalf("expected limit error, got %v", err)
		}
	})
}

func TestArtifactUploadCommand(t *testing.T) {
	fake := &fakeArtifactService{
		uploadResult: &app.ArtifactUploadResult{
			Tag:    "v1.2.0",
			Commit: "abcdef1234567890abcdef1234567890abcdef12",
			Items: []app.ArtifactUploadItem{
				{
					Rkey:        "3k1",
					URI:         "at://did:plc:repo/org.tangled.repo.artifact/3k1",
					Name:        "custom.tar.gz",
					Tag:         "v1.2.0",
					Commit:      "abcdef1234567890abcdef1234567890abcdef12",
					BlobCID:     "bafkreitest",
					Size:        4096,
					MimeType:    "application/gzip",
					DownloadURL: "https://tangled.org/aly.gg/tg/artifacts/3k1",
				},
			},
		},
	}

	cmd := newArtifactUploadCommand(fake)
	attachTestOutputFlags(cmd)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "--name", "custom.tar.gz", "/tmp/build.tar.gz"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if fake.uploadTarget.Handle != "aly.gg" || fake.uploadTarget.Repo != "tg" {
		t.Fatalf("target = %+v", fake.uploadTarget)
	}
	if fake.uploadOpts.Tag != "v1.2.0" || fake.uploadOpts.Name != "custom.tar.gz" || len(fake.uploadOpts.Files) != 1 {
		t.Fatalf("opts = %+v", fake.uploadOpts)
	}
	if !strings.Contains(out.String(), "Uploaded custom.tar.gz (4.0 KB) to v1.2.0") {
		t.Fatalf("output = %q", out.String())
	}

	// Markdown rendering
	cmdMD := newArtifactUploadCommand(fake)
	attachTestOutputFlags(cmdMD)
	out.Reset()
	cmdMD.SetOut(&out)
	cmdMD.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "--markdown", "/tmp/build.tar.gz"})
	if err := cmdMD.Execute(); err != nil {
		t.Fatalf("Execute(--markdown) error = %v", err)
	}
	if !strings.Contains(out.String(), "| ID | Name | Tag | Size | URI |") {
		t.Fatalf("markdown output = %q", out.String())
	}

	// Partial upload failure emits completed receipts in JSON alongside the error
	fake.uploadErr = errors.New("upload artifact \"second.tar.gz\" (1 of 2 already uploaded): disk full")
	cmdPartial := newArtifactUploadCommand(fake)
	attachTestOutputFlags(cmdPartial)
	out.Reset()
	cmdPartial.SetOut(&out)
	cmdPartial.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "--json", "/tmp/first.tar.gz", "/tmp/second.tar.gz"})
	err := cmdPartial.Execute()
	if err == nil || !strings.Contains(err.Error(), "1 of 2 already uploaded") {
		t.Fatalf("expected partial upload error, got %v", err)
	}
	var partial app.ArtifactUploadResult
	if jsonErr := json.Unmarshal(out.Bytes(), &partial); jsonErr != nil {
		t.Fatalf("partial JSON decode error = %v (output=%q)", jsonErr, out.String())
	}
	if len(partial.Items) != 1 || partial.Items[0].Rkey != "3k1" {
		t.Fatalf("partial items = %+v", partial.Items)
	}
}

func TestArtifactDeleteCommand(t *testing.T) {
	t.Run("AT URI without --repo skips CWD lookup", func(t *testing.T) {
		fake := &fakeArtifactService{
			cwdErr: errors.New("not a git repository"),
			deleteResult: &app.ArtifactDeleteResult{
				Rkey: "3k1",
				URI:  "at://did:plc:repo/org.tangled.repo.artifact/3k1",
			},
		}
		cmd := newArtifactDeleteCommand(fake)
		attachTestOutputFlags(cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"at://did:plc:repo/org.tangled.repo.artifact/3k1"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if fake.deleteTarget != (app.Target{}) {
			t.Fatalf("expected empty target for AT URI, got %+v", fake.deleteTarget)
		}
		if !strings.Contains(out.String(), "Deleted artifact 3k1") {
			t.Fatalf("output = %q", out.String())
		}
	})

	t.Run("delete by tag and filename", func(t *testing.T) {
		fake := &fakeArtifactService{
			deleteResult: &app.ArtifactDeleteResult{
				Rkey: "3k1",
				URI:  "at://did:plc:repo/org.tangled.repo.artifact/3k1",
				Name: "tg.tar.gz",
				Tag:  "v1.2.0",
			},
		}
		cmd := newArtifactDeleteCommand(fake)
		attachTestOutputFlags(cmd)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "tg.tar.gz"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if fake.deleteOpts.Tag != "v1.2.0" || fake.deleteOpts.Artifact != "tg.tar.gz" {
			t.Fatalf("opts = %+v", fake.deleteOpts)
		}
		if !strings.Contains(out.String(), "Deleted artifact tg.tar.gz from v1.2.0 (3k1)") {
			t.Fatalf("output = %q", out.String())
		}

		// Markdown output
		cmdMD := newArtifactDeleteCommand(fake)
		attachTestOutputFlags(cmdMD)
		out.Reset()
		cmdMD.SetOut(&out)
		cmdMD.SetArgs([]string{"--repo", "aly.gg/tg", "--tag", "v1.2.0", "--markdown", "tg.tar.gz"})
		if err := cmdMD.Execute(); err != nil {
			t.Fatalf("Execute(--markdown) error = %v", err)
		}
		if !strings.Contains(out.String(), "**Deleted:** `3k1`") || !strings.Contains(out.String(), "**Tag:** `v1.2.0`") {
			t.Fatalf("markdown output = %q", out.String())
		}
	})
}
