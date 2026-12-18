package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/atclient"
	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

func TestCreatePullFill(t *testing.T) {
	tests := []struct {
		name             string
		input            app.CreatePullInput
		commitMessage    string
		commitMessageErr error
		wantTitle        string
		wantBody         string
		wantHasBody      bool
		wantMsgCalls     int
		wantErrContain   string
	}{
		{
			name:          "populates title and body from last commit",
			input:         app.CreatePullInput{Target: migrationTarget(), Fill: true},
			commitMessage: "Add --fill\n\nDetails from the commit.\n",
			wantTitle:     "Add --fill",
			wantBody:      "Details from the commit.",
			wantHasBody:   true,
			wantMsgCalls:  1,
		},
		{
			name:          "subject only commit omits body",
			input:         app.CreatePullInput{Target: migrationTarget(), Fill: true},
			commitMessage: "Add --fill\n",
			wantTitle:     "Add --fill",
			wantHasBody:   false,
			wantMsgCalls:  1,
		},
		{
			name:          "explicit title overrides commit subject while keeping commit body",
			input:         app.CreatePullInput{Target: migrationTarget(), Fill: true, Title: "Custom title", TitleSet: true},
			commitMessage: "Commit subject\n\nCommit body.\n",
			wantTitle:     "Custom title",
			wantBody:      "Commit body.",
			wantHasBody:   true,
			wantMsgCalls:  1,
		},
		{
			name:          "explicit body overrides commit body while keeping commit subject",
			input:         app.CreatePullInput{Target: migrationTarget(), Fill: true, Body: "Custom body", BodySet: true},
			commitMessage: "Commit subject\n\nCommit body.\n",
			wantTitle:     "Commit subject",
			wantBody:      "Custom body",
			wantHasBody:   true,
			wantMsgCalls:  1,
		},
		{
			name:          "explicit empty body suppresses commit body",
			input:         app.CreatePullInput{Target: migrationTarget(), Fill: true, Body: "", BodySet: true},
			commitMessage: "Commit subject\n\nCommit body.\n",
			wantTitle:     "Commit subject",
			wantHasBody:   false,
			wantMsgCalls:  1,
		},
		{
			name:          "explicit title and body skip reading commit message",
			input:         app.CreatePullInput{Target: migrationTarget(), Fill: true, Title: "Custom title", TitleSet: true, Body: "Custom body", BodySet: true},
			commitMessage: "Unused\n\nUnused.\n",
			wantTitle:     "Custom title",
			wantBody:      "Custom body",
			wantHasBody:   true,
			wantMsgCalls:  0,
		},
		{
			name:           "explicit blank title fails fast",
			input:          app.CreatePullInput{Target: migrationTarget(), Fill: true, Title: "   ", TitleSet: true},
			commitMessage:  "Commit subject\n",
			wantErrContain: "title must not be empty",
		},
		{
			name:           "empty commit message without title fails without writing",
			input:          app.CreatePullInput{Target: migrationTarget(), Fill: true},
			commitMessage:  "\n  \n",
			wantMsgCalls:   1,
			wantErrContain: "last commit message is empty",
		},
		{
			name:             "commit message read failure aborts without writing",
			input:            app.CreatePullInput{Target: migrationTarget(), Fill: true},
			commitMessageErr: errors.New("git show failed"),
			wantMsgCalls:     1,
			wantErrContain:   "git show failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			git := service.Git.(*testGit)
			git.commitMessage = tt.commitMessage
			git.commitMessageErr = tt.commitMessageErr

			result, err := service.CreatePull(t.Context(), tt.input)
			if tt.wantErrContain != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrContain) {
					t.Fatalf("CreatePull() error = %v, want containing %q", err, tt.wantErrContain)
				}
				if len(origin.procedureMethods) != 0 {
					t.Fatalf("CreatePull() wrote on error: %v", origin.procedureMethods)
				}
				if len(git.commitMessageCalls) != tt.wantMsgCalls {
					t.Fatalf("CommitMessage calls = %d, want %d", len(git.commitMessageCalls), tt.wantMsgCalls)
				}
				return
			}
			if err != nil {
				t.Fatalf("CreatePull() error = %v", err)
			}
			if len(git.commitMessageCalls) != tt.wantMsgCalls {
				t.Fatalf("CommitMessage calls = %d, want %d", len(git.commitMessageCalls), tt.wantMsgCalls)
			}
			if result.Title != tt.wantTitle {
				t.Fatalf("result.Title = %q, want %q", result.Title, tt.wantTitle)
			}
			record := origin.procedureInputs[0]["record"].(map[string]any)
			titleField := record["title"].(map[string]any)["text"].(string)
			if titleField != tt.wantTitle {
				t.Fatalf("record title = %q, want %q", titleField, tt.wantTitle)
			}
			rawBody, hasBody := record["body"]
			if hasBody != tt.wantHasBody {
				t.Fatalf("record has body = %v (%v), want %v", hasBody, rawBody, tt.wantHasBody)
			}
			if tt.wantHasBody {
				bodyField := rawBody.(map[string]any)["text"].(string)
				if bodyField != tt.wantBody {
					t.Fatalf("record body = %q, want %q", bodyField, tt.wantBody)
				}
			}
		})
	}
}

func TestCreatePullFillUsesSelectedHeadCommit(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		//nolint:gosec // test helper invokes git with fixed arguments inside t.TempDir().
		command := exec.CommandContext(t.Context(), "git", args...)
		command.Dir = dir
		command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "--template=", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.com")
	git("commit", "--allow-empty", "-m", "base commit")
	baseTip := git("rev-parse", "HEAD")
	git("remote", "add", "origin", "https://tangled.org/owner.test/example")
	git("update-ref", "refs/remotes/origin/main", baseTip)
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	git("switch", "-c", "feature")
	git("commit", "--allow-empty", "-m", "first feature commit")
	git("commit", "--allow-empty", "-m", "Feature tip title\n\nBody from tip commit.")
	featureTip := git("rev-parse", "HEAD")

	git("switch", "main")
	git("commit", "--allow-empty", "-m", "unrelated local main commit")

	service, _, origin := migrationService(t)
	service.Git = gitutil.NewClient(io.Discard, io.Discard)
	view := service.Appview.(testAppview)
	view.refs = map[string]map[string]string{
		"did:plc:repo": {
			"refs/heads/main":    baseTip,
			"refs/heads/feature": featureTip,
		},
	}
	service.Appview = view

	result, err := service.CreatePull(t.Context(), app.CreatePullInput{
		RepoDir: dir,
		Target:  migrationTarget(),
		Head:    "feature",
		Fill:    true,
	})
	if err != nil {
		t.Fatalf("CreatePull() error = %v", err)
	}
	if result.Title != "Feature tip title" {
		t.Fatalf("result.Title = %q, want %q", result.Title, "Feature tip title")
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	if got := record["body"].(map[string]any)["text"].(string); got != "Body from tip commit." {
		t.Fatalf("record body = %q, want %q", got, "Body from tip commit.")
	}
}

func TestCreatePullFillDoesNotUploadLocalImagesFromCommitBody(t *testing.T) {
	parentDir := t.TempDir()
	childDir := filepath.Join(parentDir, "nested")
	if err := os.Mkdir(childDir, 0o700); err != nil {
		t.Fatal(err)
	}
	absImage := filepath.Join(parentDir, "secret.png")
	if err := os.WriteFile(absImage, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	localImage := filepath.Join(childDir, "local.png")
	if err := os.WriteFile(localImage, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}

	commitBody := fmt.Sprintf("Abs ![abs](%s)\nParent ![parent](../secret.png)\nLocal ![local](local.png)\nMissing ![missing](does-not-exist.png)", absImage)
	commitMessage := "Untrusted commit\n\n" + commitBody + "\n"

	tests := []struct {
		name      string
		input     app.CreatePullInput
		wantTitle string
	}{
		{
			name:      "fill alone",
			input:     app.CreatePullInput{Target: migrationTarget(), ImageDir: childDir, Fill: true},
			wantTitle: "Untrusted commit",
		},
		{
			name:      "fill with explicit title",
			input:     app.CreatePullInput{Target: migrationTarget(), ImageDir: childDir, Fill: true, Title: "Explicit title", TitleSet: true},
			wantTitle: "Explicit title",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			git := service.Git.(*testGit)
			git.commitMessage = commitMessage

			result, err := service.CreatePull(t.Context(), tt.input)
			if err != nil {
				t.Fatalf("CreatePull() error = %v", err)
			}
			if result.Title != tt.wantTitle {
				t.Fatalf("result.Title = %q, want %q", result.Title, tt.wantTitle)
			}
			if origin.uploadCalls != 0 {
				t.Fatalf("uploadCalls = %d, want 0", origin.uploadCalls)
			}
			record := origin.procedureInputs[0]["record"].(map[string]any)
			body := record["body"].(map[string]any)
			if got := body["text"].(string); got != commitBody {
				t.Fatalf("record body = %q, want %q", got, commitBody)
			}
			if blobs, hasBlobs := body["blobs"]; hasBlobs {
				t.Fatalf("unexpected uploaded blobs on commit-derived body: %v", blobs)
			}
		})
	}
}

func TestCreatePullFillUploadsLocalImagesFromExplicitBody(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "screen.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}

	service, _, origin := migrationService(t)
	git := service.Git.(*testGit)
	git.commitMessage = "Commit title\n\nCommit body that is overridden.\n"

	result, err := service.CreatePull(t.Context(), app.CreatePullInput{
		Target:   migrationTarget(),
		ImageDir: dir,
		Fill:     true,
		Body:     "Explicit ![screen](screen.png)",
		BodySet:  true,
	})
	if err != nil {
		t.Fatalf("CreatePull() error = %v", err)
	}
	if result.Title != "Commit title" {
		t.Fatalf("result.Title = %q, want %q", result.Title, "Commit title")
	}
	if origin.uploadCalls != 1 {
		t.Fatalf("uploadCalls = %d, want 1", origin.uploadCalls)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	bodyText := record["body"].(map[string]any)["text"].(string)
	if !strings.Contains(bodyText, "https://tangled.org/blob/") || strings.Contains(bodyText, "(screen.png)") {
		t.Fatalf("record body = %q, want rewritten uploaded image URL", bodyText)
	}
}

func makePullListItem(repoDID, rkey, title, state string) tangled.ListItem {
	rec := app.TicketRecord(title, "Body", "main")
	rec.State = state
	data, err := json.Marshal(rec)
	if err != nil {
		panic(err)
	}
	return tangled.ListItem{
		URI:    "at://" + repoDID + "/" + tangled.IssueCollection + "/" + rkey,
		CID:    testCID,
		Value:  data,
		Author: "did:plc:alice",
		State:  state,
	}
}

func makePatchRound(repoDID, ticketRkey, patchRkey, sourceRepo, sourceBranch string) tangled.Patch {
	var patch tangled.Patch
	patch.URI = "at://" + repoDID + "/" + tangled.PatchCollection + "/" + patchRkey
	patch.CID = testCID
	patch.Value.Ticket = ticketRkey
	patch.Value.Base.OID = strings.Repeat("b", 40)
	patch.Value.Head.OID = strings.Repeat("1", 40)
	if sourceRepo != "" || sourceBranch != "" {
		patch.Value.Source = &struct {
			Repo   string `json:"repo"`
			Branch string `json:"branch"`
		}{
			Repo:   sourceRepo,
			Branch: sourceBranch,
		}
	}
	return patch
}

func defaultCheckoutCandidates() []gitutil.RepoContext {
	return []gitutil.RepoContext{{Handle: "owner.test", Repo: "example"}}
}

func knotTicketRecordOutput(item tangled.ListItem) *atproto.GetRecordOutput {
	var value map[string]any
	if err := json.Unmarshal(item.Value, &value); err != nil {
		panic(err)
	}
	return &atproto.GetRecordOutput{
		URI:   item.URI,
		CID:   cidPointer(),
		Value: value,
	}
}

func TestViewPullInfersCurrentBranchOpenPR(t *testing.T) {
	service, _, _ := migrationService(t)
	git := service.Git.(*testGit)
	git.branch = "feat/infer"
	git.repoCandidates = defaultCheckoutCandidates()

	repoDID := "did:plc:repo"
	items := []tangled.ListItem{
		makePullListItem(repoDID, "10", "Other branch PR", "open"),
		makePullListItem(repoDID, "11", "Fork PR same branch", "open"),
		makePullListItem(repoDID, "12", "Renamed away PR", "open"),
		makePullListItem(repoDID, "13", "No patches PR", "open"),
		makePullListItem(repoDID, "14", "Missing patches PR", "open"),
		makePullListItem(repoDID, "15", "Closed PR same branch", "closed"),
		makePullListItem(repoDID, "16", "Matching PR", "open"),
	}
	patchesByURI := map[string][]tangled.Patch{
		items[0].URI: {makePatchRound(repoDID, "10", "p10", repoDID, "other")},
		items[1].URI: {makePatchRound(repoDID, "11", "p11", "did:plc:fork", "feat/infer")},
		items[2].URI: {
			makePatchRound(repoDID, "12", "p12a", repoDID, "feat/infer"),
			makePatchRound(repoDID, "12", "p12b", repoDID, "renamed-branch"),
		},
		items[3].URI: {},
		items[5].URI: {makePatchRound(repoDID, "15", "p15", repoDID, "feat/infer")},
		items[6].URI: {
			makePatchRound(repoDID, "16", "p16a", repoDID, "old-name"),
			makePatchRound(repoDID, "16", "p16b", "", "feat/infer"),
		},
	}

	var gotListOpts tangled.ListOpts
	view := service.Appview.(testAppview)
	view.listPullsHook = func(opts tangled.ListOpts) (*tangled.List, error) {
		gotListOpts = opts
		return &tangled.List{Items: items}, nil
	}
	view.listPatchesHook = func(uri string) ([]tangled.Patch, error) {
		if uri == items[4].URI {
			return nil, &atclient.APIError{StatusCode: http.StatusNotFound, Name: "RecordNotFound"}
		}
		return patchesByURI[uri], nil
	}
	view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
		if uri != items[6].URI {
			return nil, errors.New("unexpected ticket lookup: " + uri)
		}
		return &items[6], nil
	}
	service.Appview = view

	result, err := service.ViewPull(context.Background(), migrationTarget(), "", app.ViewOptions{RepoDir: "/tmp/checkout"})
	if err != nil {
		t.Fatalf("ViewPull() error = %v", err)
	}
	if gotListOpts.State != "open" || gotListOpts.MaxItems != 0 {
		t.Fatalf("ListPulls opts = %+v, want open with no MaxItems cap", gotListOpts)
	}
	if git.branchDir != "/tmp/checkout" || git.detectDir != "/tmp/checkout" || git.detectBranch != "feat/infer" {
		t.Fatalf("branchDir=%q detectDir=%q detectBranch=%q, want /tmp/checkout and feat/infer", git.branchDir, git.detectDir, git.detectBranch)
	}
	if result.Rkey != "16" || result.Title != "Matching PR" || result.SourceBranch != "feat/infer" {
		t.Fatalf("ViewPull() = %+v, want rkey 16", result)
	}
}

func TestViewPullInfersForkPRFromCheckoutOrExplicitSource(t *testing.T) {
	for _, explicitSource := range []bool{false, true} {
		name := "from checkout"
		if explicitSource {
			name = "from explicit source"
		}
		t.Run(name, func(t *testing.T) {
			service, _, source := publishedForkService(t)
			git := service.Git.(*testGit)
			git.branch = "feature"
			if !explicitSource {
				git.repoCandidates = []gitutil.RepoContext{{Handle: "owner.test", Repo: "fork"}}
			}

			repoDID := "did:plc:repo"
			upstreamPR := makePullListItem(repoDID, "10", "Upstream feature PR", "open")
			forkPR := makePullListItem(repoDID, "11", "Fork feature PR", "open")

			view := service.Appview.(testAppview)
			view.pulls = &tangled.List{Items: []tangled.ListItem{upstreamPR, forkPR}}
			view.listPatchesHook = func(uri string) ([]tangled.Patch, error) {
				switch uri {
				case upstreamPR.URI:
					return []tangled.Patch{makePatchRound(repoDID, "10", "p10", repoDID, "feature")}, nil
				case forkPR.URI:
					return []tangled.Patch{makePatchRound(repoDID, "11", "p11", "did:plc:fork", "feature")}, nil
				default:
					return nil, nil
				}
			}
			view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
				if uri != forkPR.URI {
					return nil, errors.New("unexpected ticket lookup: " + uri)
				}
				return &forkPR, nil
			}
			service.Appview = view

			opts := app.ViewOptions{RepoDir: "/tmp/fork"}
			if explicitSource {
				opts.Source = &source
			}
			result, err := service.ViewPull(context.Background(), migrationTarget(), "", opts)
			if err != nil {
				t.Fatalf("ViewPull() error = %v", err)
			}
			if result.Rkey != "11" || result.Title != "Fork feature PR" {
				t.Fatalf("ViewPull() = %+v, want fork PR 11", result)
			}
		})
	}
}

func TestViewPullCurrentBranchErrors(t *testing.T) {
	repoDID := "did:plc:repo"
	pr1 := makePullListItem(repoDID, "21", "First PR", "open")
	pr2 := makePullListItem(repoDID, "22", "Second PR", "open")
	patchErr := errors.New("appview 500")

	tests := []struct {
		name       string
		branchErr  error
		candidates []gitutil.RepoContext
		detectErr  error
		items      []tangled.ListItem
		patches    func(string) ([]tangled.Patch, error)
		wantErr    string
		wantIs     error
	}{
		{
			name:       "detached HEAD",
			branchErr:  errors.New("no current branch (detached HEAD)"),
			candidates: defaultCheckoutCandidates(),
			wantErr:    "detached HEAD",
		},
		{
			name:      "unresolvable checkout source without --source-repo",
			detectErr: errors.New("no Tangled remote candidate found"),
			wantErr:   "pass --source-repo or a pull request record key",
		},
		{
			name: "ambiguous multi-push destination without --source-repo",
			candidates: []gitutil.RepoContext{
				{Handle: "owner.test", Repo: "example"},
				{Handle: "owner.test", Repo: "fork"},
			},
			wantErr: "resolves to multiple Tangled repositories",
		},
		{
			name:       "no open pull requests",
			candidates: defaultCheckoutCandidates(),
			items:      nil,
			wantErr:    `no open pull request for branch "feature" in owner.test/example`,
		},
		{
			name:       "multiple matching open pull requests",
			candidates: defaultCheckoutCandidates(),
			items:      []tangled.ListItem{pr1, pr2},
			patches: func(uri string) ([]tangled.Patch, error) {
				rkey := backend.ExtractRKey(uri)
				return []tangled.Patch{makePatchRound(repoDID, rkey, "p"+rkey, repoDID, "feature")}, nil
			},
			wantErr: `multiple open pull requests for branch "feature" in owner.test/example: 21, 22`,
		},
		{
			name:       "patch lookup failure does not hide ambiguity",
			candidates: defaultCheckoutCandidates(),
			items:      []tangled.ListItem{pr1, pr2},
			patches: func(uri string) ([]tangled.Patch, error) {
				if uri == pr2.URI {
					return nil, patchErr
				}
				return []tangled.Patch{makePatchRound(repoDID, "21", "p21", repoDID, "feature")}, nil
			},
			wantErr: "read patches for pull request 22",
			wantIs:  patchErr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, _ := publishedForkService(t)
			git := service.Git.(*testGit)
			git.branch = "feature"
			git.branchErr = tc.branchErr
			git.repoCandidates = tc.candidates
			git.detectErr = tc.detectErr

			view := service.Appview.(testAppview)
			view.pulls = &tangled.List{Items: tc.items}
			view.listPatchesHook = tc.patches
			service.Appview = view

			_, err := service.ViewPull(context.Background(), migrationTarget(), "")
			if err == nil {
				t.Fatalf("ViewPull() succeeded, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ViewPull() error = %q, want substring %q", err.Error(), tc.wantErr)
			}
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Fatalf("ViewPull() error = %v, want wrapped %v", err, tc.wantIs)
			}
		})
	}
}

func TestViewPullDirectViaKnotInfersCurrentBranch(t *testing.T) {
	const (
		repoDID  = "did:plc:directrepodirectrepodirectre"
		ownerDID = "did:plc:ownerownerownerownerownerown"
	)
	pr1URI := "at://" + repoDID + "/" + tangled.IssueCollection + "/1"
	pr2URI := "at://" + repoDID + "/" + tangled.IssueCollection + "/2"

	closedPR := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"text": "Closed PR"},
		"state":         "closed",
		"targetBranch":  "master",
		"createdAt":     "2026-10-01T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}
	openPR := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"text": "Open Direct PR"},
		"body":          map[string]any{"text": "Details"},
		"state":         "open",
		"targetBranch":  "master",
		"createdAt":     "2026-10-05T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}
	closedPatch := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    "1",
		"base":      map[string]any{"oid": strings.Repeat("a", 40)},
		"head":      map[string]any{"oid": strings.Repeat("b", 40)},
		"source":    map[string]any{"branch": "feat/direct"},
		"createdAt": "2026-10-01T01:00:00Z",
	}
	openPatchOld := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    pr2URI,
		"base":      map[string]any{"oid": strings.Repeat("a", 40)},
		"head":      map[string]any{"oid": strings.Repeat("c", 40)},
		"source":    map[string]any{"branch": "old-branch"},
		"createdAt": "2026-10-05T01:00:00Z",
	}
	openPatchLatest := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    "2",
		"base":      map[string]any{"oid": strings.Repeat("a", 40)},
		"head":      map[string]any{"oid": strings.Repeat("d", 40)},
		"source":    map[string]any{"repo": repoDID, "branch": "feat/direct"},
		"createdAt": "2026-10-05T02:00:00Z",
	}

	k := &testKnot{
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type":       tangled.RepoCollection,
					"declaration": map[string]any{"owner": ownerDID, "name": "direct-repo"},
					"createdAt":   "2026-10-01T00:00:00Z",
				},
			},
			tangled.IssueCollection + "/2": {
				URI:   pr2URI,
				Value: openPR,
			},
		},
		listRecordsByCollection: map[string][]atproto.RecordItem{
			tangled.IssueCollection: {
				{URI: pr2URI, CID: testCID, Value: openPR},
				{URI: pr1URI, CID: testCID, Value: closedPR},
			},
			tangled.PatchCollection: {
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p1", CID: testCID, Value: closedPatch},
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p2a", CID: testCID, Value: openPatchOld},
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p2b", CID: testCID, Value: openPatchLatest},
			},
		},
	}

	service := testService(&testPDS{}, &testGit{
		branch:         "feat/direct",
		repoCandidates: []gitutil.RepoContext{{RepoDID: repoDID}},
	}, k)
	service.Appview = &offlineWatchRepo{AppviewClient: testAppview{}}
	service.Resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID: syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
				},
			},
			ownerDID: {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")},
		},
	}
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}

	pr, err := service.ViewPull(context.Background(), backend.Target{RepoDID: repoDID}, "")
	if err != nil {
		t.Fatalf("ViewPull(via=knot) error = %v", err)
	}
	if pr.Rkey != "2" || pr.Title != "Open Direct PR" || pr.SourceBranch != "feat/direct" || pr.RoundCount != 2 {
		t.Fatalf("ViewPull(via=knot) = %+v", pr)
	}
}

func TestUpdatePullRoundInfersCurrentBranchSameRepoAndEmptySourceDID(t *testing.T) {
	for _, patchSourceRepo := range []string{"did:plc:repo", ""} {
		name := "explicit source repo"
		if patchSourceRepo == "" {
			name = "empty source repo falls back to target"
		}
		t.Run(name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			git := service.Git.(*testGit)
			git.branch = "feature"
			git.repoCandidates = defaultCheckoutCandidates()

			repoDID := "did:plc:repo"
			otherPR := makePullListItem(repoDID, "10", "Other PR", "open")
			matchingPR := makePullListItem(repoDID, "42", "Feature PR", "open")
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/42": knotTicketRecordOutput(matchingPR),
			}

			view := service.Appview.(testAppview)
			view.pulls = &tangled.List{Items: []tangled.ListItem{otherPR, matchingPR}}
			view.listPatchesHook = func(uri string) ([]tangled.Patch, error) {
				switch uri {
				case otherPR.URI:
					return []tangled.Patch{makePatchRound(repoDID, "10", "p10", repoDID, "other")}, nil
				case matchingPR.URI:
					return []tangled.Patch{makePatchRound(repoDID, "42", "p42", patchSourceRepo, "feature")}, nil
				default:
					return nil, nil
				}
			}
			view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
				if uri != matchingPR.URI {
					return nil, errors.New("unexpected ticket: " + uri)
				}
				return &matchingPR, nil
			}
			service.Appview = view

			result, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{
				Target:  migrationTarget(),
				RepoDir: "/tmp/repo",
			})
			if err != nil {
				t.Fatalf("UpdatePullRound() error = %v", err)
			}
			if result.Rkey != "42" {
				t.Fatalf("result.Rkey = %q, want 42", result.Rkey)
			}
			if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "org.tangled.review.submitPatch" {
				t.Fatalf("procedureMethods = %v", origin.procedureMethods)
			}
			patch := origin.procedureInputs[0]["patch"].(map[string]any)
			if patch["ticket"] != "42" || patch["sourceRepo"] != repoDID || patch["sourceBranch"] != "feature" {
				t.Fatalf("submitted patch = %+v", patch)
			}
		})
	}
}

func TestUpdatePullRoundForkCheckoutWithoutSourceRepoNeverSelectsUpstreamPR(t *testing.T) {
	service, origin, _ := publishedForkService(t)
	git := service.Git.(*testGit)
	git.branch = "feature"
	git.repoCandidates = []gitutil.RepoContext{{Handle: "owner.test", Repo: "fork"}}

	repoDID := "did:plc:repo"
	upstreamPR := makePullListItem(repoDID, "50", "Upstream feature PR", "open")

	view := service.Appview.(testAppview)
	view.pulls = &tangled.List{Items: []tangled.ListItem{upstreamPR}}
	view.listPatchesHook = func(string) ([]tangled.Patch, error) {
		return []tangled.Patch{makePatchRound(repoDID, "50", "p50", repoDID, "feature")}, nil
	}
	service.Appview = view

	_, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{
		Target: migrationTarget(),
	})
	if err == nil || !strings.Contains(err.Error(), `no open pull request for branch "feature" from owner.test/fork in owner.test/example`) {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("unexpected writes to upstream PR: %v", origin.procedureMethods)
	}
}

func TestUpdatePullRoundInfersCurrentBranchForFork(t *testing.T) {
	service, origin, source := publishedForkService(t)
	git := service.Git.(*testGit)
	branchCalls := 0
	git.branchHook = func(string) (string, error) {
		branchCalls++
		if branchCalls == 1 {
			return "feature", nil
		}
		return "switched-branch", nil
	}
	git.commits = map[string]string{
		"upstream/main":         strings.Repeat("b", 40),
		"feature":               strings.Repeat("a", 40),
		"switched-branch":       strings.Repeat("c", 40),
		strings.Repeat("b", 40): strings.Repeat("b", 40),
	}

	repoDID := "did:plc:repo"
	sameRepoPR := makePullListItem(repoDID, "50", "Same-repo PR", "open")
	forkPR := makePullListItem(repoDID, "51", "Fork PR", "open")
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/51": knotTicketRecordOutput(forkPR),
	}

	view := service.Appview.(testAppview)
	view.pulls = &tangled.List{Items: []tangled.ListItem{sameRepoPR, forkPR}}
	view.refs = map[string]map[string]string{
		"did:plc:repo": {"refs/heads/main": strings.Repeat("b", 40)},
		"did:plc:fork": {
			"refs/heads/feature":         strings.Repeat("a", 40),
			"refs/heads/switched-branch": strings.Repeat("c", 40),
		},
	}
	view.listPatchesHook = func(uri string) ([]tangled.Patch, error) {
		switch uri {
		case sameRepoPR.URI:
			return []tangled.Patch{makePatchRound(repoDID, "50", "p50", repoDID, "feature")}, nil
		case forkPR.URI:
			return []tangled.Patch{makePatchRound(repoDID, "51", "p51", "did:plc:fork", "feature")}, nil
		default:
			return nil, nil
		}
	}
	view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
		if uri != forkPR.URI {
			return nil, errors.New("unexpected ticket: " + uri)
		}
		return &forkPR, nil
	}
	service.Appview = view

	result, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{
		Target: migrationTarget(),
		Source: &source,
		Base:   "upstream/main",
	})
	if err != nil {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if result.Rkey != "51" {
		t.Fatalf("result.Rkey = %q, want 51", result.Rkey)
	}
	if branchCalls != 1 {
		t.Fatalf("CurrentBranch calls = %d, want 1 (inferred branch must be reused)", branchCalls)
	}
	patch := origin.procedureInputs[0]["patch"].(map[string]any)
	if patch["ticket"] != "51" || patch["sourceRepo"] != "did:plc:fork" || patch["sourceBranch"] != "feature" {
		t.Fatalf("submitted patch = %+v", patch)
	}
}

func TestUpdatePullRoundRevalidatesInferredMatchBeforeSubmitting(t *testing.T) {
	repoDID := "did:plc:repo"
	tests := []struct {
		name          string
		rereadState   string
		rereadBranch  string
		wantErrSubstr string
	}{
		{
			name:          "ticket closed after inference",
			rereadState:   "closed",
			rereadBranch:  "feature",
			wantErrSubstr: `cannot update closed pull request`,
		},
		{
			name:          "ticket merged after inference",
			rereadState:   "completed",
			rereadBranch:  "feature",
			wantErrSubstr: `cannot update merged pull request`,
		},
		{
			name:          "latest patch changed branch after inference",
			rereadState:   "open",
			rereadBranch:  "other-branch",
			wantErrSubstr: `inferred pull request 42 no longer matches branch "feature"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			git := service.Git.(*testGit)
			git.branch = "feature"
			git.repoCandidates = defaultCheckoutCandidates()

			openPR := makePullListItem(repoDID, "42", "Feature PR", "open")
			rereadPR := makePullListItem(repoDID, "42", "Feature PR", tc.rereadState)
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.IssueCollection + "/42": knotTicketRecordOutput(rereadPR),
			}

			patchCalls := 0
			view := service.Appview.(testAppview)
			view.pulls = &tangled.List{Items: []tangled.ListItem{openPR}}
			view.listPatchesHook = func(string) ([]tangled.Patch, error) {
				patchCalls++
				if patchCalls == 1 {
					return []tangled.Patch{makePatchRound(repoDID, "42", "p42a", repoDID, "feature")}, nil
				}
				return []tangled.Patch{
					makePatchRound(repoDID, "42", "p42a", repoDID, "feature"),
					makePatchRound(repoDID, "42", "p42b", repoDID, tc.rereadBranch),
				}, nil
			}
			view.getTicketHook = func(string) (*tangled.ListItem, error) {
				return &rereadPR, nil
			}
			service.Appview = view

			_, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{
				Target: migrationTarget(),
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Fatalf("UpdatePullRound() error = %v, want substring %q", err, tc.wantErrSubstr)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("unexpected writes after stale inference: %v", origin.procedureMethods)
			}
		})
	}
}

func TestUpdatePullRoundDirectViaKnotUsesKnotPatchesOverStaleBobbin(t *testing.T) {
	const (
		repoDID  = "did:plc:repo"
		ownerDID = "did:plc:owner"
	)
	prURI := "at://" + repoDID + "/" + tangled.IssueCollection + "/7"
	openPR := map[string]any{
		"$type":         tangled.IssueCollection,
		"title":         map[string]any{"text": "Direct PR"},
		"state":         "open",
		"targetBranch":  "main",
		"createdAt":     "2026-10-05T00:00:00Z",
		"x-tngl-editor": ownerDID,
	}
	knotPatch := map[string]any{
		"$type":     tangled.PatchCollection,
		"ticket":    "7",
		"base":      map[string]any{"oid": strings.Repeat("b", 40)},
		"head":      map[string]any{"oid": strings.Repeat("1", 40)},
		"source":    map[string]any{"repo": repoDID, "branch": "feat/direct"},
		"createdAt": "2026-10-05T02:00:00Z",
	}

	k := &testKnot{
		records: map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {
				URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
				Value: map[string]any{
					"$type":       tangled.RepoCollection,
					"declaration": map[string]any{"owner": ownerDID, "name": "direct-repo"},
					"createdAt":   "2026-10-01T00:00:00Z",
				},
			},
			tangled.IssueCollection + "/7": {
				URI:   prURI,
				Value: openPR,
			},
		},
		listRecordsByCollection: map[string][]atproto.RecordItem{
			tangled.IssueCollection: {
				{URI: prURI, CID: testCID, Value: openPR},
			},
			tangled.PatchCollection: {
				{URI: "at://" + repoDID + "/" + tangled.PatchCollection + "/p7", CID: testCID, Value: knotPatch},
			},
		},
	}

	git := &testGit{
		branch:         "feat/direct",
		commit:         strings.Repeat("a", 40),
		repoCandidates: []gitutil.RepoContext{{RepoDID: repoDID}},
	}
	pds := &testPDS{claims: map[string]string{"direct-repo": repoDID}}
	service := testService(pds, git, k)
	service.AttestationDirectory = t.TempDir()
	service.Resolver = stubIdentityResolver{
		byDID: map[string]*identity.Identity{
			repoDID: {
				DID: syntax.DID(repoDID),
				Services: map[string]identity.ServiceEndpoint{
					"atproto_pds":  {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
					"tangled_knot": {Type: "TangledKnot", URL: "https://knot.example"},
				},
			},
			ownerDID: {DID: syntax.DID(ownerDID), Handle: syntax.Handle("alice.test")},
		},
	}
	view := service.Appview.(testAppview)
	view.listPatchesHook = func(string) ([]tangled.Patch, error) {
		// Simulate divergent/stale Bobbin round that must NOT be used under --via knot.
		return []tangled.Patch{makePatchRound(repoDID, "7", "stale", repoDID, "stale-branch")}, nil
	}
	view.refs = map[string]map[string]string{
		repoDID: {
			"refs/heads/main":        strings.Repeat("b", 40),
			"refs/heads/feat/direct": strings.Repeat("a", 40),
		},
	}
	service.Appview = view
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}

	result, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{
		Target: backend.Target{RepoDID: repoDID},
	})
	if err != nil {
		t.Fatalf("UpdatePullRound(via=knot) error = %v", err)
	}
	if result.Rkey != "7" {
		t.Fatalf("result.Rkey = %q, want 7", result.Rkey)
	}
	patch := k.procedureInputs[0]["patch"].(map[string]any)
	if patch["ticket"] != "7" || patch["sourceBranch"] != "feat/direct" {
		t.Fatalf("submitted patch = %+v", patch)
	}
}

func TestUpdatePullRoundInferenceFailureDoesNotWrite(t *testing.T) {
	service, _, origin := migrationService(t)
	git := service.Git.(*testGit)
	git.repoCandidates = defaultCheckoutCandidates()

	view := service.Appview.(testAppview)
	view.pulls = &tangled.List{}
	service.Appview = view

	_, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{
		Target: migrationTarget(),
	})
	if err == nil || !strings.Contains(err.Error(), `no open pull request for branch "feature"`) {
		t.Fatalf("UpdatePullRound() error = %v", err)
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("unexpected writes: %v", origin.procedureMethods)
	}
}

func TestPullWebURLInfersCurrentBranch(t *testing.T) {
	service, _, forkSource := publishedForkService(t)
	git := service.Git.(*testGit)
	git.branch = "feat/web"
	git.repoCandidates = defaultCheckoutCandidates()

	repoDID := "did:plc:repo"
	forkDID := "did:plc:fork"
	sameRepoItem := makePullListItem(repoDID, "16", "Same repo PR", "open")
	forkItem := makePullListItem(repoDID, "17", "Fork PR", "open")

	view := service.Appview.(testAppview)
	view.pulls = &tangled.List{Items: []tangled.ListItem{sameRepoItem, forkItem}}
	view.getTicketHook = func(uri string) (*tangled.ListItem, error) {
		switch uri {
		case sameRepoItem.URI:
			return &sameRepoItem, nil
		case forkItem.URI:
			return &forkItem, nil
		default:
			return nil, &testNotFoundError{}
		}
	}
	view.listPatchesHook = func(ticketURI string) ([]tangled.Patch, error) {
		switch ticketURI {
		case sameRepoItem.URI:
			return []tangled.Patch{makePatchRound(repoDID, "16", "p16", repoDID, "feat/web")}, nil
		case forkItem.URI:
			return []tangled.Patch{makePatchRound(repoDID, "17", "p17", forkDID, "feat/web")}, nil
		default:
			return nil, nil
		}
	}
	service.Appview = view

	got, err := service.PullWebURL(context.Background(), migrationTarget(), "", app.ViewOptions{RepoDir: "/work"})
	if err != nil {
		t.Fatalf("PullWebURL(inferred) error = %v", err)
	}
	if got != "https://tangled.org/owner.test/example/pulls/16" {
		t.Fatalf("PullWebURL(inferred) = %q, want https://tangled.org/owner.test/example/pulls/16", got)
	}
	if git.branchDir != "/work" {
		t.Fatalf("CurrentBranch dir = %q, want /work", git.branchDir)
	}

	gotFork, err := service.PullWebURL(context.Background(), migrationTarget(), "", app.ViewOptions{
		RepoDir: "/work",
		Source:  &forkSource,
	})
	if err != nil {
		t.Fatalf("PullWebURL(inferred fork) error = %v", err)
	}
	if gotFork != "https://tangled.org/owner.test/example/pulls/17" {
		t.Fatalf("PullWebURL(inferred fork) = %q, want https://tangled.org/owner.test/example/pulls/17", gotFork)
	}

	if _, err := service.PullWebURL(context.Background(), migrationTarget(), ""); err == nil {
		t.Fatal("PullWebURL(empty rkey without options) succeeded, want error")
	}
}

func publishedForkService(t *testing.T) (*app.Service, *testKnot, backend.Target) {
	t.Helper()
	service, pds, origin := migrationService(t)
	pds.claims = map[string]string{"fork": "did:plc:fork"}
	view := service.Appview.(testAppview)
	view.repos = map[string]*tangled.Repo{"at://did:plc:owner/org.tangled.repo.declaration/fork": {OwnerDID: "did:plc:owner", URI: "at://did:plc:fork/org.tangled.repo.manifest/self", Value: tangled.RepoMetadata{Name: backend.OptionalString("fork"), RepoDid: backend.OptionalString("did:plc:fork"), Knot: "knot.example"}}}
	view.ticket = &ticketList(true).Items[0]
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/3m2zq4c6pmk2a": {
			URI:   view.ticket.URI,
			CID:   cidPointer(),
			Value: app.TicketRecord("Example", "Body", "main"),
		},
	}
	service.Appview = view
	return service, origin, backend.Target{Handle: "owner.test", Repo: "fork"}
}

// The feature is one commit beyond the published target; local main is stale.
func forkPullHistory(t *testing.T) (dir, targetTip, head string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		//nolint:gosec // test helper invokes git with fixed arguments inside t.TempDir().
		command := exec.CommandContext(t.Context(), "git", args...)
		command.Dir = dir
		command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "--template=", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.com")
	git("commit", "--allow-empty", "-m", "old base")
	git("switch", "-c", "target")
	git("commit", "--allow-empty", "-m", "published target")
	targetTip = git("rev-parse", "HEAD")
	git("remote", "add", "upstream", "https://target.example/repo")
	git("update-ref", "refs/remotes/upstream/main", targetTip)
	git("switch", "-c", "feature")
	git("commit", "--allow-empty", "-m", "proposal")
	head = git("rev-parse", "HEAD")
	return dir, targetTip, head
}

func TestForkPullUsesPublishedTargetTipDespiteStaleLocalMain(t *testing.T) {
	dir, targetTip, head := forkPullHistory(t)
	for _, base := range []string{"main", "upstream/main"} {
		t.Run("create/"+base, func(t *testing.T) {
			service, origin, source := publishedForkService(t)
			service.Git = gitutil.NewClient(io.Discard, io.Discard)
			view := service.Appview.(testAppview)
			view.refs = map[string]map[string]string{
				"did:plc:repo": {"refs/heads/main": targetTip},
				"did:plc:fork": {"refs/heads/feature": head},
			}
			view.formatHook = func(repo, from, to string) {
				if repo != "did:plc:fork" || from != targetTip || to != head {
					t.Fatalf("preflight=%s %s..%s", repo, from, to)
				}
				if len(origin.procedureMethods) != 0 {
					t.Fatal("preflight ran after a write")
				}
			}
			service.Appview = view
			if _, err := service.CreatePull(context.Background(), app.CreatePullInput{RepoDir: dir, Target: migrationTarget(), Source: &source, Title: "PR", Base: base, Head: "feature"}); err != nil {
				t.Fatal(err)
			}
			patch := origin.procedureInputs[len(origin.procedureInputs)-1]["patch"].(map[string]any)
			if patch["base"].(map[string]any)["oid"] != targetTip || patch["head"].(map[string]any)["oid"] != head || patch["sourceRepo"] != "did:plc:fork" {
				t.Fatalf("submitted range=%+v", patch)
			}
		})
	}
	t.Run("update/default-merge-base", func(t *testing.T) {
		service, origin, source := publishedForkService(t)
		service.Git = gitutil.NewClient(io.Discard, io.Discard)
		view := service.Appview.(testAppview)
		view.refs = map[string]map[string]string{
			"did:plc:repo": {"refs/heads/main": targetTip},
			"did:plc:fork": {"refs/heads/feature": head},
		}
		view.mergeBaseHook = func(repos []string, base, headArg string) {
			if len(repos) != 2 || repos[0] != "did:plc:fork" || repos[1] != "did:plc:repo" || base != targetTip || headArg != head {
				t.Fatalf("mergeBase repos=%v base=%s head=%s", repos, base, headArg)
			}
		}
		view.formatHook = func(repo, from, to string) {
			if repo != "did:plc:fork" || from != targetTip || to != head {
				t.Fatalf("preflight=%s %s..%s", repo, from, to)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatal("preflight ran after a write")
			}
		}
		service.Appview = view
		if _, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{RepoDir: dir, Target: migrationTarget(), Source: &source, Rkey: "3m2zq4c6pmk2a", SourceBranch: "feature"}); err != nil {
			t.Fatal(err)
		}
		patch := origin.procedureInputs[len(origin.procedureInputs)-1]["patch"].(map[string]any)
		if patch["base"].(map[string]any)["oid"] != targetTip || patch["head"].(map[string]any)["oid"] != head || patch["sourceRepo"] != "did:plc:fork" || patch["sourceBranch"] != "feature" {
			t.Fatalf("submitted range=%+v", patch)
		}
	})
}

func TestPullPreflightFailuresDoNotWrite(t *testing.T) {
	for _, failure := range []string{"target tip missing locally", "target mirror unavailable", "patch too large"} {
		t.Run("create/"+failure, func(t *testing.T) {
			service, origin, source := publishedForkService(t)
			git := service.Git.(*testGit)
			git.pullBases["main"] = gitutil.PullBase{Revision: strings.Repeat("b", 40), Branch: "main"}
			git.commits = map[string]string{"feature": strings.Repeat("a", 40)}
			view := service.Appview.(testAppview)
			published := strings.Repeat("c", 40)
			view.refs = map[string]map[string]string{
				"did:plc:repo": {"refs/heads/main": published},
				"did:plc:fork": {"refs/heads/feature": strings.Repeat("a", 40)},
			}
			cause := &atclient.APIError{StatusCode: http.StatusRequestEntityTooLarge, Name: "PatchTooLarge"}
			switch failure {
			case "target mirror unavailable":
				view.refErr = cause
			case "patch too large":
				git.commits[published] = published
				view.formatErr = cause
			}
			service.Appview = view
			_, err := service.CreatePull(context.Background(), app.CreatePullInput{Target: migrationTarget(), Source: &source, Title: "PR", Base: "main", Head: "feature"})
			if err == nil || len(origin.procedureMethods) != 0 {
				t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
			}
			if failure == "target tip missing locally" {
				var unavailable *app.PullBaseUnavailableError
				if !errors.As(err, &unavailable) || unavailable.PublishedCommit != published || unavailable.LocalCommit != strings.Repeat("b", 40) {
					t.Fatalf("err=%v", err)
				}
			} else if !errors.Is(err, cause) {
				t.Fatalf("lost error kind: %v", err)
			}
		})
	}
	for _, failure := range []string{"target mirror unavailable", "merge base unavailable", "patch too large"} {
		t.Run("update/"+failure, func(t *testing.T) {
			service, origin, source := publishedForkService(t)
			view := service.Appview.(testAppview)
			published := strings.Repeat("c", 40)
			head := strings.Repeat("d", 40)
			view.refs = map[string]map[string]string{
				"did:plc:repo": {"refs/heads/main": published},
				"did:plc:fork": {"refs/heads/feature": head},
			}
			cause := &atclient.APIError{StatusCode: http.StatusRequestEntityTooLarge, Name: "PatchTooLarge"}
			switch failure {
			case "target mirror unavailable":
				view.refErr = cause
			case "merge base unavailable":
				view.mergeBaseErr = cause
			case "patch too large":
				view.formatErr = cause
			}
			service.Appview = view
			_, err := service.UpdatePullRound(context.Background(), app.UpdatePullRoundInput{Target: migrationTarget(), Source: &source, Rkey: "3m2zq4c6pmk2a", SourceBranch: "feature"})
			if err == nil || len(origin.procedureMethods) != 0 {
				t.Fatalf("err=%v writes=%v", err, origin.procedureMethods)
			}
			if !errors.Is(err, cause) {
				t.Fatalf("lost error kind: %v", err)
			}
		})
	}
}

func TestPullPatchErrorsIncludeStoredRange(t *testing.T) {
	service, _, _ := migrationService(t)
	view := service.Appview.(testAppview)
	view.ticket = &ticketList(true).Items[0]
	failure := &atclient.APIError{StatusCode: http.StatusRequestEntityTooLarge, Name: "PatchTooLarge"}
	view.formatErr = failure
	service.Appview = view
	_, err := service.PullPatch(context.Background(), migrationTarget(), "3m2zq4c6pmk2a")
	if !errors.Is(err, failure) {
		t.Fatalf("lost error kind: %v", err)
	}
	for _, detail := range []string{"did:plc:repo", strings.Repeat("b", 40), strings.Repeat("a", 40)} {
		if !strings.Contains(err.Error(), detail) {
			t.Fatalf("missing %s in %v", detail, err)
		}
	}
}

func setupMergeablePull(t *testing.T, title string) (*app.Service, *testKnot, *map[string]any) {
	t.Helper()
	service, _, origin := migrationService(t)
	now := time.Date(2026, 12, 17, 15, 30, 0, 0, time.UTC)
	service.WatchNow = func() time.Time { return now }

	item := ticketList(true).Items[0]
	view := service.Appview.(testAppview)
	view.ticket = &item
	var captured map[string]any
	view.mergeHook = func(_ string, input any) {
		captured = input.(map[string]any)
	}
	service.Appview = view
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/3m2zq4c6pmk2a": {
			URI:   item.URI,
			CID:   cidPointer(),
			Value: app.TicketRecord(title, "", "main"),
		},
	}
	return service, origin, &captured
}

func TestMergePullStylesAndCommitMetadata(t *testing.T) {
	fixedWhen := time.Date(2026, 12, 17, 15, 30, 0, 0, time.UTC)
	explicitWhen := time.Date(2026, 12, 1, 9, 45, 0, 0, time.FixedZone("EST", -5*3600))

	tests := []struct {
		name            string
		title           string
		input           app.MergePullInput
		wantStyle       string
		wantStyleType   string
		wantCommit      bool
		wantMessage     string
		wantAuthorName  string
		wantAuthorEmail string
		wantAuthorWhen  string
	}{
		{
			name:          "default uses merge commit with PR title message",
			title:         "Add squash support",
			input:         app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"},
			wantStyle:     "merge",
			wantStyleType: "org.tangled.temp.git.mergeCommit#mergeStyleMerge",
			wantCommit:    true,
			wantMessage:   "Merge pull request #3m2zq4c6pmk2a\n\nAdd squash support",
		},
		{
			name:          "blank title omits second paragraph in default message",
			title:         "   ",
			input:         app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleMerge},
			wantStyle:     "merge",
			wantStyleType: "org.tangled.temp.git.mergeCommit#mergeStyleMerge",
			wantCommit:    true,
			wantMessage:   "Merge pull request #3m2zq4c6pmk2a",
		},
		{
			name:            "merge commit with custom message and auto-timestamped author",
			title:           "Original title",
			input:           app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleMerge, Message: "Custom merge\n\nBody text", Author: &app.MergeAuthor{Name: "Alice", Email: "alice@example.com"}},
			wantStyle:       "merge",
			wantStyleType:   "org.tangled.temp.git.mergeCommit#mergeStyleMerge",
			wantCommit:      true,
			wantMessage:     "Custom merge\n\nBody text",
			wantAuthorName:  "Alice",
			wantAuthorEmail: "alice@example.com",
			wantAuthorWhen:  fixedWhen.Format(time.RFC3339),
		},
		{
			name:            "squash with custom message and explicit author timestamp",
			title:           "Original title",
			input:           app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleSquash, Message: "feat: squash changes", Author: &app.MergeAuthor{Name: "Bob", Email: "bob@example.com", When: explicitWhen}},
			wantStyle:       "squash",
			wantStyleType:   "org.tangled.temp.git.mergeCommit#mergeStyleSquash",
			wantCommit:      true,
			wantMessage:     "feat: squash changes",
			wantAuthorName:  "Bob",
			wantAuthorEmail: "bob@example.com",
			wantAuthorWhen:  explicitWhen.UTC().Format(time.RFC3339),
		},
		{
			name:          "squash with blank message falls back to default message",
			title:         "Improve docs",
			input:         app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleSquash, Message: " \t\n "},
			wantStyle:     "squash",
			wantStyleType: "org.tangled.temp.git.mergeCommit#mergeStyleSquash",
			wantCommit:    true,
			wantMessage:   "Merge pull request #3m2zq4c6pmk2a\n\nImprove docs",
		},
		{
			name:          "rebase sends mergeStyleRebase without commit content",
			title:         "Rebase me",
			input:         app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleRebase},
			wantStyle:     "rebase",
			wantStyleType: "org.tangled.temp.git.mergeCommit#mergeStyleRebase",
			wantCommit:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, captured := setupMergeablePull(t, tc.title)
			result, err := service.MergePull(context.Background(), tc.input)
			if err != nil {
				t.Fatalf("MergePull() error = %v", err)
			}
			if !result.Merged || !result.StatusRecorded || result.Style != tc.wantStyle {
				t.Fatalf("result = %+v, want merged+recorded style=%q", result, tc.wantStyle)
			}
			if *captured == nil {
				t.Fatal("Merge() was not called")
			}
			style, ok := (*captured)["style"].(map[string]any)
			if !ok {
				t.Fatalf("style payload = %#v", (*captured)["style"])
			}
			if style["$type"] != tc.wantStyleType {
				t.Fatalf("style.$type = %v, want %q", style["$type"], tc.wantStyleType)
			}
			commit, hasCommit := style["commit"].(map[string]any)
			if hasCommit != tc.wantCommit {
				t.Fatalf("hasCommit = %v, want %v (style=%+v)", hasCommit, tc.wantCommit, style)
			}
			if !tc.wantCommit {
				return
			}
			if commit["message"] != tc.wantMessage {
				t.Fatalf("commit.message = %q, want %q", commit["message"], tc.wantMessage)
			}
			author, hasAuthor := commit["author"].(map[string]string)
			wantAuthor := tc.wantAuthorName != ""
			if hasAuthor != wantAuthor {
				t.Fatalf("hasAuthor = %v, want %v (commit=%+v)", hasAuthor, wantAuthor, commit)
			}
			if wantAuthor {
				if author["name"] != tc.wantAuthorName || author["email"] != tc.wantAuthorEmail || author["when"] != tc.wantAuthorWhen {
					t.Fatalf("commit.author = %+v, want %q <%s> @ %s", author, tc.wantAuthorName, tc.wantAuthorEmail, tc.wantAuthorWhen)
				}
			}
		})
	}
}

func TestMergePullValidationRejectsBeforeNetwork(t *testing.T) {
	tests := []struct {
		name    string
		input   app.MergePullInput
		wantErr string
	}{
		{
			name:    "unknown style",
			input:   app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyle("fast-forward")},
			wantErr: "unsupported merge style",
		},
		{
			name:    "rebase with custom message",
			input:   app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleRebase, Message: "Custom"},
			wantErr: "not supported with rebase",
		},
		{
			name:    "rebase with custom author",
			input:   app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleRebase, Author: &app.MergeAuthor{Name: "Alice", Email: "alice@example.com"}},
			wantErr: "not supported with rebase",
		},
		{
			name:    "message exceeds lexicon limit",
			input:   app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleSquash, Message: strings.Repeat("a", app.MaxMergeCommitMessageBytes+1)},
			wantErr: "exceeds 1000000 bytes",
		},
		{
			name:    "message contains NUL byte",
			input:   app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleMerge, Message: "hello\x00world"},
			wantErr: "NUL",
		},
		{
			name:    "author missing email",
			input:   app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleMerge, Author: &app.MergeAuthor{Name: "Alice"}},
			wantErr: "Name <email>",
		},
		{
			name:    "author contains newline",
			input:   app.MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: app.MergeStyleSquash, Author: &app.MergeAuthor{Name: "Alice\nBob", Email: "alice@example.com"}},
			wantErr: "Name <email>",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, _ := migrationService(t)
			view := service.Appview.(testAppview)
			view.getTicketHook = func(string) (*tangled.ListItem, error) {
				t.Fatal("invalid merge input reached the appview")
				return nil, errors.New("unexpected lookup")
			}
			view.mergeHook = func(string, any) {
				t.Fatal("invalid merge input reached merge endpoint")
			}
			service.Appview = view

			_, err := service.MergePull(context.Background(), tc.input)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("MergePull() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}
