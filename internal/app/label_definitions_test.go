package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bluesky-social/indigo/atproto/identity"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func storedLabelDef(name, color, createdAt string) map[string]any {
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

func labelDefService(t *testing.T, definitions []tangled.LabelDefinition, records map[string]*atproto.GetRecordOutput) (*Service, *testKnot) {
	t.Helper()
	service, _, origin := migrationService(t)
	view := service.appview.(testAppview)
	view.labelDefinitionsHook = func(repoDID string) (*tangled.LabelDefinitionList, error) {
		if repoDID != "did:plc:repo" {
			t.Errorf("definitions read for %q", repoDID)
		}
		return &tangled.LabelDefinitionList{Items: definitions}, nil
	}
	service.appview = view
	origin.records = records
	listItems := make([]atproto.RecordItem, 0, len(definitions))
	for _, def := range definitions {
		cid := def.CID
		if cid == "" {
			cid = testCID
		}
		createdAt := def.CreatedAt
		if createdAt == "" {
			createdAt = "2026-10-01T00:00:00Z"
		}
		listItems = append(listItems, atproto.RecordItem{
			URI:   def.URI,
			CID:   cid,
			Value: storedLabelDef(def.Name, def.Color, createdAt),
		})
	}
	origin.listRecordsByCollection = map[string][]atproto.RecordItem{
		tangled.LabelDefinitionCollection: listItems,
	}
	return service, origin
}

func TestDeriveLabelKey(t *testing.T) {
	tests := []struct {
		name    string
		want    string
		wantErr bool
	}{
		{name: "bug", want: "bug"},
		{name: "Needs Review", want: "needs-review"},
		{name: "area:cli", want: "area-cli"},
		{name: "  needs: review!! ", want: "needs-review"},
		{name: "v1.2_rc~x", want: "v1.2_rc~x"},
		{name: "C++ 20", want: "c-20"},
		{name: strings.Repeat("a", 70), want: strings.Repeat("a", 64)},
		{name: strings.Repeat("a", 63) + " b", want: strings.Repeat("a", 63)},
		{name: "🔥", wantErr: true},
		{name: ".", wantErr: true},
		{name: "..", wantErr: true},
		{name: "!!!", wantErr: true},
		{name: "   ", wantErr: true},
	}
	for _, test := range tests {
		got, err := DeriveLabelKey(test.name)
		if (err != nil) != test.wantErr {
			t.Fatalf("DeriveLabelKey(%q) err=%v, wantErr=%v", test.name, err, test.wantErr)
		}
		if got != test.want {
			t.Fatalf("DeriveLabelKey(%q) = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestValidateLabelNameKeyAndColor(t *testing.T) {
	if err := validateLabelName(""); err == nil {
		t.Fatal("accepted empty name")
	}
	if err := validateLabelName("   "); err == nil {
		t.Fatal("accepted whitespace-only name")
	}
	if err := validateLabelName(strings.Repeat("a", 65)); err == nil {
		t.Fatal("accepted 65-character name")
	}
	if err := validateLabelName(strings.Repeat("a", 64)); err != nil {
		t.Fatalf("rejected 64-character name: %v", err)
	}

	for _, validKey := range []string{"bug", "area:cli", "good-first_issue.2~x"} {
		if err := validateLabelKey(validKey); err != nil {
			t.Fatalf("validateLabelKey(%q) unexpected error: %v", validKey, err)
		}
	}
	for _, invalidKey := range []string{"", ".", "..", "has space", "bad/key", "did:plc:aaaabbbbccccddddeeeeffff", "did:web:example.com", strings.Repeat("k", 65)} {
		if err := validateLabelKey(invalidKey); err == nil {
			t.Fatalf("validateLabelKey(%q) accepted invalid key", invalidKey)
		}
	}

	colorTests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "a855f7", want: "#A855F7"},
		{raw: "#a855f7", want: "#A855F7"},
		{raw: " #a5f ", want: "#A5F"},
		{raw: "a5f8", want: "#A5F8"},
		{raw: "#11223344", want: "#11223344"},
		{raw: "red", wantErr: true},
		{raw: "#12", wantErr: true},
		{raw: "#12345", wantErr: true},
		{raw: "#gggggg", wantErr: true},
	}
	for _, test := range colorTests {
		got, err := normalizeLabelColor(test.raw)
		if (err != nil) != test.wantErr {
			t.Fatalf("normalizeLabelColor(%q) err=%v, wantErr=%v", test.raw, err, test.wantErr)
		}
		if got != test.want {
			t.Fatalf("normalizeLabelColor(%q) = %q, want %q", test.raw, got, test.want)
		}
	}
}

func TestListLabelsForwardsOptionsAndWarnings(t *testing.T) {
	service, _, _ := migrationService(t)
	total := int64(2)
	var seenOpts tangled.LabelDefinitionListOpts
	view := service.appview.(testAppview)
	view.labelDefinitionsWithOptHook = func(_ string, opts tangled.LabelDefinitionListOpts) (*tangled.LabelDefinitionList, error) {
		seenOpts = opts
		return &tangled.LabelDefinitionList{
			Items: []tangled.LabelDefinition{
				{URI: "at://did:plc:repo/org.tangled.label.definition/bug", CID: testCID, Key: "bug", Name: "bug", Color: "#EF4444", CreatedAt: "2026-10-01T00:00:00Z"},
			},
			Total:    &total,
			Warnings: []tangled.RecordWarning{{URI: "at://did:plc:repo/org.tangled.label.definition/bad", Error: "invalid"}},
		}, nil
	}
	service.appview = view

	result, err := service.ListLabels(context.Background(), migrationTarget(), LabelListOptions{Limit: 1, Order: "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if seenOpts != (tangled.LabelDefinitionListOpts{MaxItems: 1, Order: "desc"}) {
		t.Fatalf("opts=%+v", seenOpts)
	}
	if result.Total == nil || *result.Total != 2 || len(result.Items) != 1 || result.Items[0].Key != "bug" || len(result.Warnings) != 1 {
		t.Fatalf("result=%+v", result)
	}
	if _, err := service.ListLabels(context.Background(), migrationTarget(), LabelListOptions{Limit: -1}); err == nil {
		t.Fatal("accepted negative limit")
	}
	if _, err := service.ListLabels(context.Background(), migrationTarget(), LabelListOptions{Order: "sideways"}); err == nil {
		t.Fatal("accepted invalid order")
	}
}

func TestListLabelsDirectViaKnotSortsAndLimits(t *testing.T) {
	service, _, origin := migrationService(t)
	if err := service.SetReadVia("knot"); err != nil {
		t.Fatal(err)
	}
	repoDID := "did:plc:repo"
	service.resolver = testResolver{
		identity: &identity.Identity{
			DID: "did:plc:repo",
			Services: map[string]identity.ServiceEndpoint{
				"atproto_pds": {Type: "AtprotoPersonalDataServer", URL: "https://knot.example"},
			},
		},
	}
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.RepoCollection + "/self": {
			URI: "at://" + repoDID + "/" + tangled.RepoCollection + "/self",
			CID: cidPointer(),
			Value: map[string]any{
				"$type":       tangled.RepoCollection,
				"declaration": map[string]any{"owner": "did:plc:alice", "name": "project"},
				"createdAt":   "2026-10-01T00:00:00Z",
			},
		},
	}
	origin.listRecordsByCollection = map[string][]atproto.RecordItem{
		tangled.LabelDefinitionCollection: {
			{URI: "at://" + repoDID + "/" + tangled.LabelDefinitionCollection + "/older", CID: "cid-1", Value: storedLabelDef("older", "#111111", "2026-10-01T00:00:00Z")},
			{URI: "at://" + repoDID + "/" + tangled.LabelDefinitionCollection + "/newer", CID: "cid-2", Value: storedLabelDef("newer", "#222222", "2026-10-02T00:00:00Z")},
		},
	}

	result, err := service.ListLabels(context.Background(), Target{RepoDID: repoDID}, LabelListOptions{Order: "desc", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total == nil || *result.Total != 2 {
		t.Fatalf("total=%v, want 2", result.Total)
	}
	if len(result.Items) != 1 || result.Items[0].Key != "newer" {
		t.Fatalf("items=%+v", result.Items)
	}

	ascResult, err := service.ListLabels(context.Background(), Target{RepoDID: repoDID}, LabelListOptions{Order: "asc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ascResult.Items) != 2 || ascResult.Items[0].Key != "older" || ascResult.Items[1].Key != "newer" {
		t.Fatalf("asc items=%+v", ascResult.Items)
	}
}

func TestCreateLabelDerivesKeyNormalizesColorAndWritesRecord(t *testing.T) {
	service, origin := labelDefService(t, nil, nil)

	result, err := service.CreateLabel(context.Background(), CreateLabelInput{
		Target: migrationTarget(),
		Name:   "Needs Review",
		Color:  "a855f7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Key != "needs-review" || result.Name != "Needs Review" || result.Color != "#A855F7" {
		t.Fatalf("result=%+v", result)
	}
	if result.CreatedAt != "" {
		t.Fatalf("CreateLabel returned unverified local createdAt %q", result.CreatedAt)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "createdAt") {
		t.Fatalf("CreateLabel JSON should omit unverified createdAt: %s", encoded)
	}
	if result.URI != "at://did:plc:repo/"+tangled.LabelDefinitionCollection+"/needs-review" || result.CID != testCID {
		t.Fatalf("receipt=%+v", result)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.createRecord" {
		t.Fatalf("methods=%v", origin.procedureMethods)
	}
	input := origin.procedureInputs[0]
	if input["collection"] != tangled.LabelDefinitionCollection || input["rkey"] != "needs-review" {
		t.Fatalf("input=%+v", input)
	}
	record := input["record"].(map[string]any)
	if record["$type"] != tangled.LabelDefinitionCollection || record["name"] != "Needs Review" || record["color"] != "#A855F7" || record["createdAt"] == "" {
		t.Fatalf("record=%+v", record)
	}
}

func TestCreateLabelWithExplicitKeyAndNoColor(t *testing.T) {
	service, origin := labelDefService(t, nil, nil)

	result, err := service.CreateLabel(context.Background(), CreateLabelInput{
		Target: migrationTarget(),
		Name:   "good first issue",
		Key:    "gfi",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Key != "gfi" || result.Color != "" {
		t.Fatalf("result=%+v", result)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	if _, hasColor := record["color"]; hasColor {
		t.Fatalf("unexpected color field: %+v", record)
	}
}

func TestCreateLabelValidatesBeforeWriting(t *testing.T) {
	tests := []CreateLabelInput{
		{Target: migrationTarget(), Name: ""},
		{Target: migrationTarget(), Name: "!!!"},
		{Target: migrationTarget(), Name: "bug", Key: "bad key"},
		{Target: migrationTarget(), Name: "bug", Color: "not-a-color"},
	}
	for _, input := range tests {
		service, origin := labelDefService(t, nil, nil)
		if _, err := service.CreateLabel(context.Background(), input); err == nil {
			t.Fatalf("accepted invalid input: %+v", input)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("invalid create wrote: %v", origin.procedureMethods)
		}
	}
}

func TestEditLabelByNameKeyURIAndClearColor(t *testing.T) {
	defs := []tangled.LabelDefinition{
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review", Key: "needs-review", Name: "Needs Review", Color: "#A855F7"},
	}
	records := map[string]*atproto.GetRecordOutput{
		tangled.LabelDefinitionCollection + "/needs-review": {
			URI:   "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review",
			CID:   cidPointer(),
			Value: storedLabelDef("Needs Review", "#A855F7", "2026-10-01T00:00:00Z"),
		},
	}

	newName := "review"
	newColor := "22c55e"
	t.Run("by name updates name and color", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		result, err := service.EditLabel(context.Background(), EditLabelInput{
			Target:   migrationTarget(),
			Selector: "Needs Review",
			Name:     &newName,
			Color:    &newColor,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Key != "needs-review" || result.Name != "review" || result.Color != "#22C55E" || result.CreatedAt != "2026-10-01T00:00:00Z" {
			t.Fatalf("result=%+v", result)
		}
		saved := savedRecord(t, origin)
		if saved["name"] != "review" || saved["color"] != "#22C55E" || saved["createdAt"] != "2026-10-01T00:00:00Z" {
			t.Fatalf("saved=%+v", saved)
		}
	})

	t.Run("by key clears color", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		result, err := service.EditLabel(context.Background(), EditLabelInput{
			Target:     migrationTarget(),
			Selector:   "needs-review",
			ClearColor: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Color != "" || result.Name != "Needs Review" {
			t.Fatalf("result=%+v", result)
		}
		saved := savedRecord(t, origin)
		if _, hasColor := saved["color"]; hasColor {
			t.Fatalf("color not cleared: %+v", saved)
		}
	})

	t.Run("by AT-URI bypasses catalog", func(t *testing.T) {
		service, origin := labelDefService(t, nil, records)
		result, err := service.EditLabel(context.Background(), EditLabelInput{
			Target:   migrationTarget(),
			Selector: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review",
			Name:     &newName,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Name != "review" || result.Color != "#A855F7" {
			t.Fatalf("result=%+v", result)
		}
		if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.putRecord" {
			t.Fatalf("methods=%v", origin.procedureMethods)
		}
	})

	t.Run("no-op edit does not write", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		sameName := "Needs Review"
		sameColor := "a855f7"
		result, err := service.EditLabel(context.Background(), EditLabelInput{
			Target:   migrationTarget(),
			Selector: "needs-review",
			Name:     &sameName,
			Color:    &sameColor,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("idempotent edit wrote: %v", origin.procedureMethods)
		}
		if result.CID != testCID {
			t.Fatalf("result=%+v", result)
		}
	})

	t.Run("ignores stale Bobbin catalog and resolves against Knot", func(t *testing.T) {
		staleBobbin := []tangled.LabelDefinition{
			{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/a", Key: "a", Name: "Review"},
		}
		service, origin := labelDefService(t, staleBobbin, nil)
		// On the Knot, label "a" was renamed to "Ready" and label "b" now owns "Review".
		origin.listRecordsByCollection = map[string][]atproto.RecordItem{
			tangled.LabelDefinitionCollection: {
				{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/a", CID: "cid-a", Value: storedLabelDef("Ready", "", "2026-10-01T00:00:00Z")},
				{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/b", CID: "cid-b", Value: storedLabelDef("Review", "#A855F7", "2026-10-02T00:00:00Z")},
			},
		}
		result, err := service.EditLabel(context.Background(), EditLabelInput{
			Target:   migrationTarget(),
			Selector: "  review  ",
			Name:     &newName,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Key != "b" {
			t.Fatalf("edited key=%q, want b", result.Key)
		}
		if origin.procedureInputs[0]["rkey"] != "b" || origin.procedureInputs[0]["swapRecord"] != "cid-b" {
			t.Fatalf("put input=%+v", origin.procedureInputs[0])
		}
	})
}

func TestEditLabelRejectsConflictsAmbiguityAndStaleCID(t *testing.T) {
	defs := []tangled.LabelDefinition{
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/bug", Key: "bug", Name: "bug"},
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/bug-2", Key: "bug-2", Name: "bug"},
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/alpha", Key: "alpha", Name: "beta"},
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/gamma", Key: "gamma", Name: "alpha"},
	}
	records := map[string]*atproto.GetRecordOutput{
		tangled.LabelDefinitionCollection + "/bug": {
			URI:   "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/bug",
			CID:   cidPointer(),
			Value: storedLabelDef("bug", "", "2026-10-01T00:00:00Z"),
		},
	}
	renamed := "defect"
	color := "#ffffff"

	t.Run("empty edit", func(t *testing.T) {
		service, _ := labelDefService(t, defs, records)
		if _, err := service.EditLabel(context.Background(), EditLabelInput{Target: migrationTarget(), Selector: "bug"}); err == nil {
			t.Fatal("accepted empty edit")
		}
	})

	t.Run("conflicting color and clear-color", func(t *testing.T) {
		service, _ := labelDefService(t, defs, records)
		if _, err := service.EditLabel(context.Background(), EditLabelInput{Target: migrationTarget(), Selector: "bug", Color: &color, ClearColor: true}); err == nil {
			t.Fatal("accepted conflicting color flags")
		}
	})

	t.Run("ambiguous duplicate name and key", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		_, err := service.EditLabel(context.Background(), EditLabelInput{Target: migrationTarget(), Selector: "bug", Name: &renamed})
		if !errors.Is(err, ErrAmbiguousLabel) {
			t.Fatalf("err=%v, want ErrAmbiguousLabel", err)
		}
		_, err = service.EditLabel(context.Background(), EditLabelInput{Target: migrationTarget(), Selector: "alpha", Name: &renamed})
		if !errors.Is(err, ErrAmbiguousLabel) {
			t.Fatalf("err=%v, want ErrAmbiguousLabel", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("ambiguous edit wrote: %v", origin.procedureMethods)
		}
	})

	t.Run("stale expected CID", func(t *testing.T) {
		service, origin := labelDefService(t, nil, records)
		_, err := service.EditLabel(context.Background(), EditLabelInput{
			Target:      migrationTarget(),
			Selector:    "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/bug",
			Name:        &renamed,
			ExpectedCID: "stale-cid",
		})
		if err == nil || !strings.Contains(err.Error(), "expected CID") {
			t.Fatalf("err=%v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("stale CID edit wrote: %v", origin.procedureMethods)
		}
	})

	t.Run("ambiguous case-insensitive fallback", func(t *testing.T) {
		caseDefs := []tangled.LabelDefinition{
			{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/k1", Key: "k1", Name: "Bug"},
			{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/k2", Key: "k2", Name: "bug"},
		}
		service, origin := labelDefService(t, caseDefs, nil)
		_, err := service.EditLabel(context.Background(), EditLabelInput{Target: migrationTarget(), Selector: "BUG", Name: &renamed})
		if !errors.Is(err, ErrAmbiguousLabel) {
			t.Fatalf("err=%v, want ErrAmbiguousLabel", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("ambiguous case-fold edit wrote: %v", origin.procedureMethods)
		}
	})

	t.Run("unknown label", func(t *testing.T) {
		service, _ := labelDefService(t, defs, nil)
		_, err := service.EditLabel(context.Background(), EditLabelInput{Target: migrationTarget(), Selector: "missing", Name: &renamed})
		if !errors.Is(err, ErrUnknownLabel) {
			t.Fatalf("err=%v, want ErrUnknownLabel", err)
		}
	})
}

func TestDeleteLabelUsesSwapRecordAndSupportsSelectors(t *testing.T) {
	defs := []tangled.LabelDefinition{
		{URI: "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review", Key: "needs-review", Name: "Needs Review", Color: "#A855F7"},
	}
	records := map[string]*atproto.GetRecordOutput{
		tangled.LabelDefinitionCollection + "/needs-review": {
			URI:   "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review",
			CID:   cidPointer(),
			Value: storedLabelDef("Needs Review", "#A855F7", "2026-10-01T00:00:00Z"),
		},
	}

	service, origin := labelDefService(t, defs, records)
	result, err := service.DeleteLabel(context.Background(), DeleteLabelInput{
		Target:   migrationTarget(),
		Selector: "Needs Review",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := &LabelDeleteResult{
		Key:  "needs-review",
		Name: "Needs Review",
		URI:  "at://did:plc:repo/" + tangled.LabelDefinitionCollection + "/needs-review",
	}
	if !reflect.DeepEqual(result, want) {
		t.Fatalf("result=%+v, want %+v", result, want)
	}
	if len(origin.procedureMethods) != 1 || origin.procedureMethods[0] != "com.atproto.repo.deleteRecord" {
		t.Fatalf("methods=%v", origin.procedureMethods)
	}
	input := origin.procedureInputs[0]
	if input["collection"] != tangled.LabelDefinitionCollection || input["rkey"] != "needs-review" || input["swapRecord"] != testCID {
		t.Fatalf("delete input=%+v", input)
	}

	t.Run("rejects stale expected CID", func(t *testing.T) {
		service, origin := labelDefService(t, defs, records)
		_, err := service.DeleteLabel(context.Background(), DeleteLabelInput{
			Target:      migrationTarget(),
			Selector:    "needs-review",
			ExpectedCID: "other-cid",
		})
		if err == nil || !strings.Contains(err.Error(), "expected CID") {
			t.Fatalf("err=%v", err)
		}
		if len(origin.procedureMethods) != 0 {
			t.Fatalf("stale CID delete wrote: %v", origin.procedureMethods)
		}
	})
}
