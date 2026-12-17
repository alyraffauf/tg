package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bluesky-social/indigo/atproto/identity"
	"github.com/bluesky-social/indigo/atproto/syntax"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/internal/gitutil"
	"github.com/alyraffauf/tg/tangled"
)

type assigneeTestResolver struct {
	base     identityResolver
	byHandle map[string]string
	byDID    map[string]string
}

func (r assigneeTestResolver) ResolveHandle(ctx context.Context, handle string) (*identity.Identity, error) {
	if did, ok := r.byHandle[handle]; ok {
		return &identity.Identity{DID: syntax.DID(did), Handle: syntax.Handle(handle)}, nil
	}
	return r.base.ResolveHandle(ctx, handle)
}

func (r assigneeTestResolver) ResolveDID(ctx context.Context, did string) (*identity.Identity, error) {
	if handle := r.byDID[did]; handle != "" {
		return &identity.Identity{DID: syntax.DID(did), Handle: syntax.Handle(handle)}, nil
	}
	return r.base.ResolveDID(ctx, did)
}

func (r assigneeTestResolver) ResolvePDS(ctx context.Context, did string) (string, error) {
	return r.base.ResolvePDS(ctx, did)
}

func assigneeService(t *testing.T, ticket map[string]any) (*Service, *testKnot) {
	t.Helper()
	service, _, origin := migrationService(t)
	service.resolver = assigneeTestResolver{
		base: service.resolver,
		byHandle: map[string]string{
			"owner.test": "did:plc:owner",
			"alice.test": "did:plc:alice",
			"bob.test":   "did:plc:bob",
			"carol.test": "did:plc:carol",
		},
		byDID: map[string]string{
			"did:plc:owner": "owner.test",
			"did:plc:alice": "alice.test",
			"did:plc:bob":   "bob.test",
			"did:plc:carol": "carol.test",
		},
	}
	if ticket != nil {
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.IssueCollection + "/" + labelTicketKey: {
				URI:   "at://did:plc:repo/" + tangled.IssueCollection + "/" + labelTicketKey,
				CID:   cidPointer(),
				Value: ticket,
			},
		}
	}
	return service, origin
}

func TestAssignIssueAndPullMutations(t *testing.T) {
	for _, pull := range []bool{false, true} {
		kind := "issue"
		if pull {
			kind = "pull"
		}
		t.Run(kind+"/add-me-handle-did-and-dedup", func(t *testing.T) {
			ticket := storedTicket(map[string]any{"key": "bug"})
			ticket["title"] = "Legacy title"
			if pull {
				ticket["targetBranch"] = "main"
			}
			service, origin := assigneeService(t, ticket)

			assign := service.AssignIssue
			if pull {
				assign = service.AssignPull
			}
			result, err := assign(context.Background(), AssignTicketInput{
				Target: migrationTarget(),
				Rkey:   labelTicketKey,
				Assignees: AssigneeEditInput{
					Add: []string{"me", "@bob.test", "did:plc:owner", "did:plc:carol", "bob.test"},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			wantStored := []any{"did:plc:alice", "did:plc:owner", "did:plc:bob", "did:plc:carol"}
			if !reflect.DeepEqual(saved["assignees"], wantStored) {
				t.Fatalf("saved assignees = %v, want %v", saved["assignees"], wantStored)
			}
			if !reflect.DeepEqual(saved["tangledLabels"], []any{labelToken("bug")}) {
				t.Fatalf("tangledLabels = %v", saved["tangledLabels"])
			}
			wantAuthors := []Author{
				{DID: "did:plc:alice", Handle: "alice.test"},
				{DID: "did:plc:owner", Handle: "owner.test"},
				{DID: "did:plc:bob", Handle: "bob.test"},
				{DID: "did:plc:carol", Handle: "carol.test"},
			}
			if !reflect.DeepEqual(result.Assignees, wantAuthors) {
				t.Fatalf("result.Assignees = %+v, want %+v", result.Assignees, wantAuthors)
			}
		})

		t.Run(kind+"/remove-and-add", func(t *testing.T) {
			ticket := storedTicket()
			ticket["assignees"] = []any{"did:plc:alice", "did:plc:owner"}
			if pull {
				ticket["targetBranch"] = "main"
			}
			service, origin := assigneeService(t, ticket)

			assign := service.AssignIssue
			if pull {
				assign = service.AssignPull
			}
			result, err := assign(context.Background(), AssignTicketInput{
				Target: migrationTarget(),
				Rkey:   labelTicketKey,
				Assignees: AssigneeEditInput{
					Add:    []string{"bob.test"},
					Remove: []string{"me"},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			if !reflect.DeepEqual(saved["assignees"], []any{"did:plc:alice", "did:plc:bob"}) {
				t.Fatalf("saved assignees = %v", saved["assignees"])
			}
			want := []Author{
				{DID: "did:plc:alice", Handle: "alice.test"},
				{DID: "did:plc:bob", Handle: "bob.test"},
			}
			if !reflect.DeepEqual(result.Assignees, want) {
				t.Fatalf("result.Assignees = %+v, want %+v", result.Assignees, want)
			}
		})

		t.Run(kind+"/remove-last-omits-field", func(t *testing.T) {
			ticket := storedTicket()
			if pull {
				ticket["targetBranch"] = "main"
			}
			service, origin := assigneeService(t, ticket)

			assign := service.AssignIssue
			if pull {
				assign = service.AssignPull
			}
			result, err := assign(context.Background(), AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: AssigneeEditInput{Remove: []string{"alice.test"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			if _, present := saved["assignees"]; present {
				t.Fatalf("assignees should be omitted when empty: %+v", saved["assignees"])
			}
			if result.Assignees == nil || len(result.Assignees) != 0 {
				t.Fatalf("result.Assignees = %#v, want empty non-nil slice", result.Assignees)
			}
		})

		t.Run(kind+"/clear-alone-and-clear-with-add", func(t *testing.T) {
			ticket := storedTicket()
			ticket["assignees"] = []any{"did:plc:alice", "did:plc:bob"}
			if pull {
				ticket["targetBranch"] = "main"
			}
			service, origin := assigneeService(t, ticket)

			assign := service.AssignIssue
			if pull {
				assign = service.AssignPull
			}
			cleared, err := assign(context.Background(), AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: AssigneeEditInput{Clear: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved := savedRecord(t, origin)
			if _, present := saved["assignees"]; present {
				t.Fatalf("assignees should be omitted after clear: %+v", saved["assignees"])
			}
			if len(cleared.Assignees) != 0 {
				t.Fatalf("cleared.Assignees = %+v", cleared.Assignees)
			}

			// Clear and replace in one operation.
			ticket2 := storedTicket()
			ticket2["assignees"] = []any{"did:plc:alice", "did:plc:bob"}
			if pull {
				ticket2["targetBranch"] = "main"
			}
			service2, origin2 := assigneeService(t, ticket2)
			assign2 := service2.AssignIssue
			if pull {
				assign2 = service2.AssignPull
			}
			replaced, err := assign2(context.Background(), AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: AssigneeEditInput{Clear: true, Add: []string{"carol.test"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			saved2 := savedRecord(t, origin2)
			if !reflect.DeepEqual(saved2["assignees"], []any{"did:plc:carol"}) {
				t.Fatalf("saved2 assignees = %v", saved2["assignees"])
			}
			if !reflect.DeepEqual(replaced.Assignees, []Author{{DID: "did:plc:carol", Handle: "carol.test"}}) {
				t.Fatalf("replaced.Assignees = %+v", replaced.Assignees)
			}
		})
	}
}

func TestAssignTicketNoOpDoesNotWrite(t *testing.T) {
	tests := []struct {
		name      string
		stored    any
		edit      AssigneeEditInput
		wantCount int
	}{
		{
			name:      "adding existing assignee",
			stored:    []any{"did:plc:alice"},
			edit:      AssigneeEditInput{Add: []string{"alice.test"}},
			wantCount: 1,
		},
		{
			name:      "removing absent assignee",
			stored:    []any{"did:plc:alice"},
			edit:      AssigneeEditInput{Remove: []string{"bob.test"}},
			wantCount: 1,
		},
		{
			name:      "clearing already unassigned ticket",
			stored:    nil,
			edit:      AssigneeEditInput{Clear: true},
			wantCount: 0,
		},
		{
			name:      "clearing and re-adding identical ordered list",
			stored:    []any{"did:plc:alice", "did:plc:bob"},
			edit:      AssigneeEditInput{Clear: true, Add: []string{"alice.test", "bob.test"}},
			wantCount: 2,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ticket := storedTicket()
			if test.stored == nil {
				delete(ticket, "assignees")
			} else {
				ticket["assignees"] = test.stored
			}
			service, origin := assigneeService(t, ticket)
			result, err := service.AssignIssue(context.Background(), AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: test.edit,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("no-op assign wrote to knot: %v", origin.procedureMethods)
			}
			if result.CID != testCID || result.Rkey != labelTicketKey || len(result.Assignees) != test.wantCount {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}

func TestAssignTicketValidationRejectsBeforeWrite(t *testing.T) {
	tests := []struct {
		name    string
		edit    AssigneeEditInput
		wantErr error
		unauth  bool
	}{
		{name: "empty edit", edit: AssigneeEditInput{}},
		{name: "clear with remove", edit: AssigneeEditInput{Clear: true, Remove: []string{"alice.test"}}, wantErr: ErrConflictingAssigneeFlags},
		{name: "invalid did", edit: AssigneeEditInput{Add: []string{"did:nope"}}, wantErr: ErrInvalidAssignee},
		{name: "blank assignee", edit: AssigneeEditInput{Add: []string{"   "}}, wantErr: ErrInvalidAssignee},
		{name: "bare at sign", edit: AssigneeEditInput{Add: []string{"@"}}, wantErr: ErrInvalidAssignee},
		{name: "unauthenticated me", edit: AssigneeEditInput{Add: []string{"me"}}, wantErr: ErrNotAuthenticated, unauth: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, origin := assigneeService(t, storedTicket())
			if test.unauth {
				service.sessions = customDIDSessions{err: ErrNotAuthenticated}
			}
			_, err := service.AssignIssue(context.Background(), AssignTicketInput{
				Target:    migrationTarget(),
				Rkey:      labelTicketKey,
				Assignees: test.edit,
			})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if test.wantErr != nil && !errors.Is(err, test.wantErr) {
				t.Fatalf("err = %v, want %v", err, test.wantErr)
			}
			if len(origin.procedureMethods) != 0 {
				t.Fatalf("rejected assign wrote: %v", origin.procedureMethods)
			}
		})
	}
}

func TestAssignTicketKindAndExpectedCIDGuards(t *testing.T) {
	service, origin := assigneeService(t, storedTicket())
	if _, err := service.AssignPull(context.Background(), AssignTicketInput{
		Target:    migrationTarget(),
		Rkey:      labelTicketKey,
		Assignees: AssigneeEditInput{Add: []string{"bob.test"}},
	}); err == nil {
		t.Fatal("AssignPull accepted an issue ticket")
	}
	if _, err := service.AssignIssue(context.Background(), AssignTicketInput{
		Target:      migrationTarget(),
		Rkey:        labelTicketKey,
		ExpectedCID: "stale-cid",
		Assignees:   AssigneeEditInput{Add: []string{"bob.test"}},
	}); err == nil {
		t.Fatal("AssignIssue accepted stale ExpectedCID")
	}
	if len(origin.procedureMethods) != 0 {
		t.Fatalf("guarded calls wrote: %v", origin.procedureMethods)
	}
}

func TestCreateIssueWithAssignees(t *testing.T) {
	service, origin := assigneeService(t, nil)
	_, err := service.CreateIssueWithInput(context.Background(), CreateIssueInput{
		Target:    migrationTarget(),
		Title:     "Assigned issue",
		Body:      "Details",
		Assignees: []string{"me", "@alice.test", "did:plc:owner"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
		t.Fatalf("writes = %v", origin.procedureMethods)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	want := []any{"did:plc:owner", "did:plc:alice"}
	if !reflect.DeepEqual(record["assignees"], want) {
		t.Fatalf("record.assignees = %v, want %v", record["assignees"], want)
	}

	// Invalid assignee rejects before writing.
	service2, origin2 := assigneeService(t, nil)
	_, err = service2.CreateIssueWithInput(context.Background(), CreateIssueInput{
		Target:    migrationTarget(),
		Title:     "Bad assignee",
		Assignees: []string{"did:bad"},
	})
	if !errors.Is(err, ErrInvalidAssignee) {
		t.Fatalf("err = %v, want %v", err, ErrInvalidAssignee)
	}
	if len(origin2.procedureMethods) != 0 {
		t.Fatalf("invalid create wrote: %v", origin2.procedureMethods)
	}
}

func TestCreatePullWithAssignees(t *testing.T) {
	dir, targetTip, head := forkPullHistory(t)
	service, origin := assigneeService(t, nil)
	service.git = gitutil.NewClient(io.Discard, io.Discard)
	view := service.appview.(testAppview)
	view.refs = map[string]map[string]string{
		"did:plc:repo": {
			"refs/heads/main":    targetTip,
			"refs/heads/feature": head,
		},
	}
	service.appview = view

	_, err := service.CreatePull(context.Background(), CreatePullInput{
		RepoDir:   dir,
		Target:    migrationTarget(),
		Title:     "Assigned PR",
		Body:      "Details",
		Base:      "upstream/main",
		Head:      "feature",
		Assignees: []string{"me", "bob.test", "did:plc:owner"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(origin.procedureMethods) != 2 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
		t.Fatalf("writes = %v", origin.procedureMethods)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	want := []any{"did:plc:owner", "did:plc:bob"}
	if !reflect.DeepEqual(record["assignees"], want) {
		t.Fatalf("record.assignees = %v, want %v", record["assignees"], want)
	}

	// Fill + Assignees populates commit text and assigns without scanning commit body for local images.
	serviceFill, originFill := assigneeService(t, nil)
	serviceFill.git = gitutil.NewClient(io.Discard, io.Discard)
	serviceFill.appview = view
	createdFill, err := serviceFill.CreatePull(context.Background(), CreatePullInput{
		RepoDir:   dir,
		Target:    migrationTarget(),
		Fill:      true,
		Base:      "upstream/main",
		Head:      "feature",
		Assignees: []string{"me", "bob.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if createdFill.Title != "proposal" {
		t.Fatalf("filled title = %q, want %q", createdFill.Title, "proposal")
	}
	fillRecord := originFill.procedureInputs[0]["record"].(map[string]any)
	if !reflect.DeepEqual(fillRecord["assignees"], want) {
		t.Fatalf("filled record.assignees = %v, want %v", fillRecord["assignees"], want)
	}

	// Invalid assignee rejects before creating ticket or submitting patch.
	service2, origin2 := assigneeService(t, nil)
	service2.git = gitutil.NewClient(io.Discard, io.Discard)
	service2.appview = view
	_, err = service2.CreatePull(context.Background(), CreatePullInput{
		RepoDir:   dir,
		Target:    migrationTarget(),
		Title:     "Bad assignee PR",
		Base:      "upstream/main",
		Head:      "feature",
		Assignees: []string{"did:bad"},
	})
	if !errors.Is(err, ErrInvalidAssignee) {
		t.Fatalf("err = %v, want %v", err, ErrInvalidAssignee)
	}
	if len(origin2.procedureMethods) != 0 {
		t.Fatalf("invalid create pull wrote: %v", origin2.procedureMethods)
	}
}

func TestViewAndListPopulateAssignees(t *testing.T) {
	service, _ := assigneeService(t, nil)
	assignedRecord := ticketRecord("Assigned", "Body", "")
	assignedRecord.Assignees = []string{"did:plc:alice", "did:plc:bob"}
	assignedData, err := json.Marshal(assignedRecord)
	if err != nil {
		t.Fatal(err)
	}
	unassignedRecord := ticketRecord("Unassigned", "", "")
	unassignedData, err := json.Marshal(unassignedRecord)
	if err != nil {
		t.Fatal(err)
	}

	view := service.appview.(testAppview)
	view.ticket = &tangled.ListItem{
		URI:    "at://did:plc:repo/" + tangled.IssueCollection + "/" + labelTicketKey,
		CID:    testCID,
		Value:  assignedData,
		Author: "did:plc:owner",
		State:  "open",
	}
	view.issues = &tangled.List{
		Items: []tangled.ListItem{
			*view.ticket,
			{
				URI:    "at://did:plc:repo/" + tangled.IssueCollection + "/unassigned",
				CID:    testCID,
				Value:  unassignedData,
				Author: "did:plc:owner",
				State:  "open",
			},
		},
	}
	service.appview = view

	viewed, err := service.ViewIssue(context.Background(), migrationTarget(), labelTicketKey)
	if err != nil {
		t.Fatal(err)
	}
	wantAssignees := []Author{
		{DID: "did:plc:alice", Handle: "alice.test"},
		{DID: "did:plc:bob", Handle: "bob.test"},
	}
	if !reflect.DeepEqual(viewed.Assignees, wantAssignees) {
		t.Fatalf("viewed.Assignees = %+v, want %+v", viewed.Assignees, wantAssignees)
	}

	listed, err := service.ListIssues(context.Background(), migrationTarget(), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 2 {
		t.Fatalf("items = %+v", listed.Items)
	}
	if !reflect.DeepEqual(listed.Items[0].Assignees, wantAssignees) {
		t.Fatalf("listed assigned = %+v, want %+v", listed.Items[0].Assignees, wantAssignees)
	}
	encoded, err := json.Marshal(listed.Items[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"assignees":[]`) {
		t.Fatalf("unassigned item JSON = %s", encoded)
	}
}

func TestAssignOverlapRemovalWinsLikeTangled010(t *testing.T) {
	t.Run("removes existing account named in both add and remove", func(t *testing.T) {
		ticket := storedTicket()
		ticket["assignees"] = []any{"did:plc:owner", "did:plc:alice"}
		service, origin := assigneeService(t, ticket)

		result, err := service.AssignIssue(context.Background(), AssignTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Assignees: AssigneeEditInput{
				Add:    []string{"me", "bob.test"},
				Remove: []string{"owner.test"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		saved := savedRecord(t, origin)
		if !reflect.DeepEqual(saved["assignees"], []any{"did:plc:alice", "did:plc:bob"}) {
			t.Fatalf("saved assignees = %v", saved["assignees"])
		}
		want := []Author{
			{DID: "did:plc:alice", Handle: "alice.test"},
			{DID: "did:plc:bob", Handle: "bob.test"},
		}
		if !reflect.DeepEqual(result.Assignees, want) {
			t.Fatalf("result.Assignees = %+v, want %+v", result.Assignees, want)
		}
	})

	t.Run("adding and removing an absent account is a no-op", func(t *testing.T) {
		ticket := storedTicket()
		delete(ticket, "assignees")
		service, origin := assigneeService(t, ticket)

		result, err := service.AssignIssue(context.Background(), AssignTicketInput{
			Target: migrationTarget(),
			Rkey:   labelTicketKey,
			Assignees: AssigneeEditInput{
				Add:    []string{"me"},
				Remove: []string{"did:plc:owner"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("no-op overlap wrote: %v", origin.procedureMethods)
		}
		if len(result.Assignees) != 0 {
			t.Fatalf("result.Assignees = %+v", result.Assignees)
		}
	})
}

type blockingDIDResolver struct {
	identityResolver

	blockedDID string
}

func (r blockingDIDResolver) ResolveDID(ctx context.Context, did string) (*identity.Identity, error) {
	if did == r.blockedDID {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return r.identityResolver.ResolveDID(ctx, did)
}

func TestAssignFallsBackToDIDWhenPostWriteHandleLookupTimesOut(t *testing.T) {
	ticket := storedTicket()
	ticket["assignees"] = []any{"did:plc:slow"}
	service, _ := assigneeService(t, ticket)
	service.httpClient = &http.Client{Timeout: 50 * time.Millisecond}
	service.resolver = blockingDIDResolver{
		identityResolver: service.resolver,
		blockedDID:       "did:plc:slow",
	}

	start := time.Now()
	result, err := service.AssignIssue(context.Background(), AssignTicketInput{
		Target:    migrationTarget(),
		Rkey:      labelTicketKey,
		Assignees: AssigneeEditInput{Add: []string{"bob.test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("AssignIssue blocked for %v waiting on handle lookup", elapsed)
	}
	want := []Author{
		{DID: "did:plc:slow", Handle: "did:plc:slow"},
		{DID: "did:plc:bob", Handle: "bob.test"},
	}
	if !reflect.DeepEqual(result.Assignees, want) {
		t.Fatalf("result.Assignees = %+v, want %+v", result.Assignees, want)
	}
}

func TestAssignRoutingDirectViaKnotAndNonNativeRepo(t *testing.T) {
	t.Run("direct via knot resolves repo by DID and writes", func(t *testing.T) {
		ticket := storedTicket()
		service, origin := assigneeService(t, ticket)
		if err := service.SetReadVia("knot"); err != nil {
			t.Fatal(err)
		}
		origin.records[tangled.RepoCollection+"/self"] = &atproto.GetRecordOutput{
			URI: "at://did:plc:repo/" + tangled.RepoCollection + "/self",
			CID: cidPointer(),
			Value: map[string]any{
				"$type": tangled.RepoCollection,
				"declaration": map[string]any{
					"owner": "did:plc:owner",
					"name":  "repo",
				},
				"createdAt": "2026-10-01T00:00:00Z",
			},
		}

		result, err := service.AssignIssue(context.Background(), AssignTicketInput{
			Target:    Target{RepoDID: "did:plc:repo"},
			Rkey:      labelTicketKey,
			Assignees: AssigneeEditInput{Add: []string{"bob.test"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		saved := savedRecord(t, origin)
		if !reflect.DeepEqual(saved["assignees"], []any{"did:plc:alice", "did:plc:bob"}) {
			t.Fatalf("saved assignees = %v", saved["assignees"])
		}
		if result.CID == "" {
			t.Fatalf("missing CID in result: %+v", result)
		}
	})

	t.Run("rejects fostered repository without native social writes", func(t *testing.T) {
		service, origin := assigneeService(t, storedTicket())
		origin.capabilities = []string{}
		if err := service.SetFosterKnot("foster.example"); err != nil {
			t.Fatal(err)
		}
		if _, err := service.AssignIssue(context.Background(), AssignTicketInput{
			Target:    migrationTarget(),
			Rkey:      labelTicketKey,
			Assignees: AssigneeEditInput{Add: []string{"bob.test"}},
		}); err == nil || !strings.Contains(err.Error(), "social writes") {
			t.Fatalf("err = %v, want social writes error", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("non-native assign wrote: %v", origin.procedureMethods)
		}
	})
}
